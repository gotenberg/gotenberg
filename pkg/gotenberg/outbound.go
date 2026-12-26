package gotenberg

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dlclark/regexp2/v2"
	"github.com/hashicorp/go-retryablehttp"
	"golang.org/x/net/proxy"
)

// ErrNonPublicIP indicates that an outbound URL targets an IP address that
// is not reachable on the public internet. This covers loopback, RFC1918
// private, link-local, unspecified, multicast, and IPv6 unique-local
// (fc00::/7) addresses, as well as their IPv4-mapped IPv6 wrappers (for
// example [::ffff:127.0.0.1]).
var ErrNonPublicIP = errors.New("non-public IP")

// ErrFiltered happens when a value is rejected by an allow-list or a
// deny-list, or when it cannot be validated and [OutboundPolicy.Decide] fails closed.
// Callers map it to a generic 403: the specific reason stays in the operator
// logs so a client cannot probe the lists.
var ErrFiltered = errors.New("value filtered")

// ErrUnresolvableHost happens when the host of an outbound URL cannot be
// resolved. [OutboundPolicy.Decide] returns it as an [UnresolvableHostError], which
// also matches [ErrFiltered], so callers that only match the latter still
// fail closed.
var ErrUnresolvableHost = errors.New("unresolvable host")

// UnresolvableHostError is the error of an outbound URL whose host does not
// resolve. Unlike a policy refusal, it reveals nothing of the allow-list, the
// deny-list or the IP policy: callers may name the host to the client. It
// matches [ErrUnresolvableHost] and [ErrFiltered].
type UnresolvableHostError struct {
	// Host is the host of the URL, as [url.URL.Hostname] reads it.
	Host string
	// Err is the resolver's error.
	Err error
}

// Error returns the host and the resolver's error.
func (e *UnresolvableHostError) Error() string {
	return fmt.Sprintf("resolve %q: %v", e.Host, e.Err)
}

// Is reports whether target is [ErrUnresolvableHost] or [ErrFiltered].
func (e *UnresolvableHostError) Is(target error) bool {
	return target == ErrUnresolvableHost || target == ErrFiltered
}

// Unwrap returns the resolver's error.
func (e *UnresolvableHostError) Unwrap() error {
	return e.Err
}

// The rules [FilterRule] names.
const (
	// FilterRuleDenyList refuses a URL a deny-list expression matches.
	FilterRuleDenyList = "deny-list"
	// FilterRuleAllowList refuses a URL no allow-list expression matches.
	FilterRuleAllowList = "allow-list"
	// FilterRulePrivateIP refuses a host that resolves to a non-public
	// address, with [OutboundPolicy.DenyPrivateIPs].
	FilterRulePrivateIP = "private-ip"
	// FilterRulePublicIP refuses a host that resolves to a public address,
	// with [OutboundPolicy.DenyPublicIPs].
	FilterRulePublicIP = "public-ip"
	// FilterRuleOutboundDeny refuses a host or an address that
	// [OutboundPolicy.Deny] matches and [OutboundPolicy.DenyExcept] does not.
	FilterRuleOutboundDeny = "outbound-deny"
	// FilterRuleUnresolvableHost refuses a host that does not resolve.
	FilterRuleUnresolvableHost = "unresolvable-host"
	// FilterRuleInvalidURL refuses a URL that does not parse, or has no host.
	FilterRuleInvalidURL = "invalid-url"
	// FilterRulePattern refuses a URL a list expression cannot be evaluated
	// against, failing closed.
	FilterRulePattern = "pattern-error"
)

// refusalError is an outbound URL a filter refused. It matches [ErrFiltered],
// and its message ends as a wrapped [ErrFiltered] would.
type refusalError struct {
	rule string
	// value is the value of the outbound-deny flags that refused the URL, for
	// [FilterRuleOutboundDeny].
	value   string
	message string
}

func (e *refusalError) Error() string {
	return e.message + ": " + ErrFiltered.Error()
}

func (e *refusalError) Is(target error) bool {
	return target == ErrFiltered
}

// refuse returns the refusal of an outbound URL by rule.
func refuse(rule, format string, args ...any) error {
	return &refusalError{rule: rule, message: fmt.Sprintf(format, args...)}
}

// refuseDenied returns the refusal of an outbound URL by rule, a value of the
// outbound-deny flags.
func refuseDenied(rule OutboundRule, format string, args ...any) error {
	return &refusalError{rule: FilterRuleOutboundDeny, value: rule.String(), message: fmt.Sprintf(format, args...)}
}

// RefuseOutbound returns the refusal of an outbound URL by a rule of the
// caller's own, which [FilterRule] names and [LogOutboundRefusal] logs. It
// matches [ErrFiltered].
func RefuseOutbound(rule, message string) error {
	return &refusalError{rule: rule, message: message}
}

// FilterRule names the rule that refused an outbound URL, one of the
// FilterRule constants or a rule given to [RefuseOutbound], or returns ""
// when err is no refusal.
func FilterRule(err error) string {
	var (
		refusal      *refusalError
		unresolvable *UnresolvableHostError
	)

	switch {
	case errors.As(err, &refusal):
		return refusal.rule
	case errors.As(err, &unresolvable):
		return FilterRuleUnresolvableHost
	case errors.Is(err, ErrFiltered):
		return FilterRuleInvalidURL
	default:
		return ""
	}
}

// LogOutboundRefusal records, at warn level, an outbound request err tells
// the filters refused: the URL, without its credentials, query and fragment
// ([RedactURL]), which may hold secrets such as the signature of a presigned
// URL, and the rule ([FilterRule]), with the value that denies the URL for
// [FilterRuleOutboundDeny]. ctx is the client request's, so that the record
// carries its trace. The refusal reaches the logs only: the client
// never learns the policy.
func LogOutboundRefusal(ctx context.Context, logger *slog.Logger, message, rawURL string, err error) {
	attrs := append([]slog.Attr{slog.String("url", RedactURL(rawURL))}, RefusalAttrs(err)...)

	logger.LogAttrs(ctx, slog.LevelWarn, message, attrs...)
}

// RefusalAttrs returns what a log record says of an outbound URL err tells the
// filters refused: the rule ([FilterRule]), and the value that denies the URL
// for [FilterRuleOutboundDeny]. It returns nil when err is no refusal.
func RefusalAttrs(err error) []slog.Attr {
	rule := FilterRule(err)
	if rule == "" {
		return nil
	}

	attrs := []slog.Attr{slog.String("rule", rule)}

	var refusal *refusalError
	if errors.As(err, &refusal) && refusal.value != "" {
		attrs = append(attrs, slog.String("value", refusal.value))
	}

	return attrs
}

// ErrPublicIP indicates that an outbound URL targets an IP address that is
// reachable on the public internet. It is returned when a caller opts
// into denying public destinations via [OutboundPolicy.DenyPublicIPs]; typical use
// cases are air-gapped or data-governed deployments where Gotenberg must
// only talk to hosts on a private network.
var ErrPublicIP = errors.New("public IP")

// netipResolver is the subset of [net.Resolver] used by [resolveHost].
// Defining it as an interface allows tests to substitute a stub resolver.
type netipResolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// outboundResolver is the resolver that [resolveHost] is given. It is a
// package-level variable so that tests can substitute a stub resolver.
var outboundResolver netipResolver = net.DefaultResolver

// singleLookup is a resolver for one URL, which asks outboundResolver once and
// gives the same answer again: the policies that judge the URL see the same
// addresses, which are the ones the request connects to.
type singleLookup struct {
	host  string
	addrs []netip.Addr
	err   error
}

// LookupNetIP implements netipResolver.
func (l *singleLookup) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	if l.host != host {
		l.host = host
		l.addrs, l.err = outboundResolver.LookupNetIP(ctx, network, host)
	}

	return l.addrs, l.err
}

// outboundDialer is the underlying dialer used by [secureDialContext]. It is
// a package-level variable so that tests can replace it.
var outboundDialer = &net.Dialer{
	Timeout:   30 * time.Second,
	KeepAlive: 30 * time.Second,
}

// nonPublicIPv6Prefixes lists IPv6 ranges that the standard library does
// not classify via [netip.Addr] helpers but that must not be considered
// public:
//
//   - 2002::/16    6to4 (RFC 3056, deprecated by RFC 7526). Bits 16-47
//     embed an IPv4 destination, including private ones.
//   - 2001::/23    IETF protocol assignments (RFC 2928, RFC 6890). Includes
//     Teredo 2001::/32 (RFC 4380), whose bits 96-127 embed an IPv4
//     destination, including private ones, and benchmarking 2001:2::/48
//     (RFC 5180), the twin of 198.18.0.0/15 below. Rejected wholesale, like
//     192.0.0.0/24.
//   - 64:ff9b::/96 NAT64 well-known prefix (RFC 6052). Low 32 bits
//     embed an IPv4 destination translated by a NAT64 gateway.
//   - 64:ff9b:1::/48 NAT64 local-use prefix (RFC 8215). Same risk.
//   - fec0::/10    Deprecated site-local (RFC 3879). Not covered by
//     [netip.Addr.IsPrivate] which only handles fc00::/7.
//   - ::/96        IPv4-compatible IPv6 (deprecated). Embeds an IPv4
//     destination and is not handled by [netip.Addr.Unmap].
//   - 2001:db8::/32 Documentation range (RFC 3849). Never routable.
//   - 100::/64     Discard prefix (RFC 6666).
//   - 100:0:0:1::/64 Dummy prefix (RFC 9780). Never routable.
//   - 3fff::/20    Documentation range (RFC 9637). Never routable.
//   - 5f00::/16    Segment Routing (SRv6) SIDs (RFC 9602). Not globally
//     reachable.
//
// Together with the [netip.Addr] helpers, these cover every block of the IANA
// IPv6 Special-Purpose Address Registry that is not globally reachable.
var nonPublicIPv6Prefixes = []netip.Prefix{
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("2001::/23"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("fec0::/10"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("100:0:0:1::/64"),
	netip.MustParsePrefix("3fff::/20"),
	netip.MustParsePrefix("5f00::/16"),
}

// nonPublicIPv4Prefixes lists IPv4 ranges that the [netip.Addr] helpers do
// not classify but that must not be considered public:
//
//   - 100.64.0.0/10 Carrier-grade NAT (RFC 6598). Routable inside provider
//     and cluster networks, and Alibaba Cloud serves instance metadata from
//     100.100.100.200.
//   - 198.18.0.0/15 Benchmarking (RFC 2544). Never routed on the internet.
//   - 0.0.0.0/8     "This network" (RFC 791, RFC 6890). [netip.Addr.IsUnspecified]
//     only covers 0.0.0.0, while Docker Desktop answers its host gateway at
//     0.250.250.254, which reaches the host.
//   - 192.0.0.0/24  IETF protocol assignments (RFC 6890). Not globally
//     reachable.
//   - 192.0.2.0/24, 198.51.100.0/24, 203.0.113.0/24 Documentation (RFC 5737).
//     Never routable, like 2001:db8::/32 above.
//   - 192.88.99.0/24 Deprecated 6to4 relay anycast (RFC 7526), including the
//     6a44 relay 192.88.99.2 (RFC 6751).
//   - 240.0.0.0/4   Reserved (RFC 1112), including the limited broadcast
//     255.255.255.255.
//
// Together with the [netip.Addr] helpers, these cover every block of the IANA
// IPv4 Special-Purpose Address Registry that is not globally reachable.
var nonPublicIPv4Prefixes = []netip.Prefix{
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

// IsPublicIP reports whether addr is reachable on the public internet. It
// returns false for loopback, private (RFC1918), link-local, unspecified,
// multicast, and unique-local addresses. IPv4-mapped IPv6 addresses are
// unmapped before evaluation so that [::ffff:127.0.0.1] is correctly
// identified as loopback.
//
// IPv6 prefixes that tunnel or translate to an embedded IPv4 destination
// (6to4, Teredo, NAT64) are rejected wholesale rather than recursed into,
// because a host that routes them implicitly trusts the IPv4 mapping and
// the prefixes themselves are deprecated or translation-only. See
// [nonPublicIPv6Prefixes] and [nonPublicIPv4Prefixes] for the full lists
// and rationale.
//
// An IPv6 zone identifier is ignored, so [::%1] classifies the same as [::].
func IsPublicIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return false
	}
	// A zone does not change where a non-link-local address routes, but
	// [netip.Prefix.Contains] never matches a zoned address and
	// [netip.Addr.IsUnspecified] compares the zone too. Keeping it would let
	// http://[::%251]/ or any zoned address in the prefixes below pass as
	// public.
	addr = addr.WithZone("").Unmap()
	switch {
	case addr.IsLoopback(),
		addr.IsPrivate(),
		addr.IsLinkLocalUnicast(),
		addr.IsLinkLocalMulticast(),
		addr.IsMulticast(),
		addr.IsUnspecified(),
		addr.IsInterfaceLocalMulticast():
		return false
	}
	if addr.Is4() {
		for _, p := range nonPublicIPv4Prefixes {
			if p.Contains(addr) {
				return false
			}
		}
	}
	if addr.Is6() {
		for _, p := range nonPublicIPv6Prefixes {
			if p.Contains(addr) {
				return false
			}
		}
	}
	return true
}

// ResolveAndCheckPublic resolves host and rejects any resolved address
// that fails [IsPublicIP] with [ErrNonPublicIP]. It is the strict
// equivalent of [OutboundPolicy.Decide] with [OutboundPolicy.DenyPrivateIPs]
// for a bare host. Callers that need a different policy should use an
// [OutboundPolicy].
func ResolveAndCheckPublic(ctx context.Context, host string) ([]netip.Addr, error) {
	return resolveHost(ctx, outboundResolver, host, true, false)
}

// resolveHost resolves host with resolver and returns the addresses. When denyPrivate
// is true, a non-public address is rejected with [ErrNonPublicIP]. When
// denyPublic is true, a public address is rejected with [ErrPublicIP].
// Both checks may be active at the same time, in which case any
// resolved address fails and the caller must rely on an allow-list
// bypass.
func resolveHost(ctx context.Context, resolver netipResolver, host string, denyPrivate, denyPublic bool) ([]netip.Addr, error) {
	if host == "" {
		return nil, errors.New("empty host")
	}

	check := func(a netip.Addr) error {
		public := IsPublicIP(a)
		if denyPublic && public {
			return fmt.Errorf("%q: %w", a, ErrPublicIP)
		}
		if denyPrivate && !public {
			return fmt.Errorf("%q: %w", a, ErrNonPublicIP)
		}
		return nil
	}

	if addr, err := netip.ParseAddr(host); err == nil {
		if err := check(addr); err != nil {
			return nil, err
		}
		return []netip.Addr{addr}, nil
	}
	addrs, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("resolve %q: %w", host, err)
	}
	if len(addrs) == 0 {
		return nil, fmt.Errorf("resolve %q: no addresses returned", host)
	}
	for _, a := range addrs {
		if err := check(a); err != nil {
			return nil, fmt.Errorf("%q resolves to rejected address %w", host, err)
		}
	}
	return addrs, nil
}

// OutboundDecision is the result of validating an outbound URL via
// [OutboundPolicy.Decide]. Callers use it to dial the destination either directly
// (operator-approved destination, Bypass true) or via [DialPinned] so
// that the connect targets the IPs resolved at validation time. Passing
// the decision to the dialer closes the window between validation and
// connect that DNS rebinding exploits.
type OutboundDecision struct {
	// Bypass is true when an allow-list pattern matched the URL, or an
	// exception matched its host, and no other rule judges its addresses. The
	// operator has explicitly opted into the destination; the caller
	// should dial directly without an additional IP check.
	Bypass bool

	// Pinned holds the IPs resolved for the URL host. The caller should
	// dial one of these via [DialPinned] to prevent DNS rebinding between
	// validation and connect.
	Pinned []netip.Addr

	// Target is the host and port [OutboundPolicy.HostMapping] sent the
	// request to, or empty when no rule applied. The caller connects there instead
	// of the URL's host and port: by name when Bypass is true, on its port
	// through Pinned otherwise.
	Target string
}

// outboundDecisionKey is the context key under which an [OutboundDecision]
// is stored.
type outboundDecisionKey struct{}

// outboundProxiedKey is the context key under which [outboundRoundTripper]
// records that the environment proxy will carry this request, so that the
// dialer knows the address it receives is the proxy's rather than the
// destination's.
type outboundProxiedKey struct{}

// HostMapping rewrites the host and port a request connects to, the way
// Chromium's --host-resolver-rules do: the URL keeps its host, so the
// allow-list, the deny-list, the Host header and TLS still see it. It returns
// host and port unchanged when no rule applies, and an error when a rule
// leaves the host without an address.
type HostMapping func(host, port string) (string, string, error)

// httpLikeScheme reports whether scheme is one of http, https, ws, or wss.
// Only these schemes go through the IP-based address check; data, blob,
// file, and other schemes are filtered by the regex layer alone.
func httpLikeScheme(scheme string) bool {
	switch scheme {
	case "http", "https", "ws", "wss":
		return true
	}
	return false
}

// ErrNotWebURL happens when [RequireWebURL] refuses a URL that is not an
// absolute http or https URL with a host.
var ErrNotWebURL = errors.New("not an absolute http or https URL with a host")

// RequireWebURL returns an error wrapping [ErrNotWebURL] unless rawURL is an
// absolute http or https URL with a host.
//
// [OutboundPolicy.Decide] accepts any other scheme, as Chromium needs file: and data:
// URLs to pass. Callers that only ever send an HTTP request, such as the
// webhook and the download from features, must call this first, as such a
// request fails on a scheme that [OutboundPolicy.Decide] let through.
func RequireWebURL(rawURL string) error {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return fmt.Errorf("parse URL: %w", ErrNotWebURL)
	}

	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("scheme %q: %w", scheme, ErrNotWebURL)
	}

	if parsed.Hostname() == "" {
		return fmt.Errorf("no host: %w", ErrNotWebURL)
	}

	return nil
}

// Decide parses rawURL, judges it by the policy's rules, and resolves its
// host. It returns the resulting [OutboundDecision] so the caller can pin the
// dial to the IPs that were resolved here and skip a second DNS lookup later,
// which closes the DNS rebinding window that affects callers that only receive
// an error from [OutboundPolicy.Filter].
//
// The semantics:
//
//  1. The URL is parsed, its scheme and host lowercased, and any userinfo
//     dropped from the form the regexes see. The request still carries the
//     credentials.
//  2. AllowList and DenyList apply against the normalized form with OR
//     semantics. DenyList always applies.
//  3. The rest concerns http, https, ws, and wss URLs. A host that a Deny rule
//     matches by name is refused before any lookup, unless a DenyExcept rule
//     matches it by name too, or judges addresses and may still cover it.
//     DenyExcept reads the host of the URL, never the one HostMapping gives:
//     Deny reads both.
//  4. The host, after HostMapping rewrote it, is resolved and every resolved
//     address must satisfy DenyPrivateIPs and DenyPublicIPs, unless the
//     allow-list matched, and Deny, unless DenyExcept matched the host or
//     covers the address.
//
// The decision carries Pinned with the resolved addresses. It carries Bypass
// true instead when the allow-list matched the URL, or DenyExcept the host,
// and no other rule judges the addresses: the host is then not resolved at all.
//
// A policy that [NewOutboundPolicy] made with others lets a URL through when
// each of them does too. The addresses are pinned as soon as one of them judged
// them.
//
// Callers that dial the destination themselves must honor Bypass and
// Pinned: bypassed URLs dial the hostname directly (operator opt-in);
// pinned URLs must dial one of Pinned via [DialPinned].
func (p *OutboundPolicy) Decide(ctx context.Context, rawURL string, deadline time.Time) (OutboundDecision, error) {
	if len(p.others) == 0 {
		return p.decide(ctx, outboundResolver, rawURL, deadline)
	}

	resolver := new(singleLookup)
	decision, err := p.decide(ctx, resolver, rawURL, deadline)
	if err != nil {
		return OutboundDecision{}, err
	}

	for _, other := range p.others {
		// Only the module of a policy maps hosts, so the target stays.
		judged, err := other.decide(ctx, resolver, rawURL, deadline)
		if err != nil {
			return OutboundDecision{}, err
		}
		if !judged.Bypass {
			decision.Bypass, decision.Pinned = false, judged.Pinned
		}
	}

	return decision, nil
}

// decide is [OutboundPolicy.Decide] for the rules of p alone, which looks hosts
// up with resolver.
func (p *OutboundPolicy) decide(ctx context.Context, resolver netipResolver, rawURL string, deadline time.Time) (OutboundDecision, error) {
	// Each match is bounded by [PatternMatchTimeout] rather than by the
	// remaining budget, so an already-spent deadline no longer surfaces from
	// the match itself. Schemes that resolve a host still learn about it from
	// resolveHost, but a non-matching file:// or data: URL returns before that
	// point, so check it here to keep failing closed on every path.
	if !time.Now().Before(deadline) {
		return OutboundDecision{}, context.DeadlineExceeded
	}

	parsed, normalized, err := normalizeOutboundURL(rawURL)
	if err != nil {
		return OutboundDecision{}, err
	}

	allowMatched := false
	if len(p.AllowList) > 0 {
		for _, pattern := range p.AllowList {
			ok, err := MatchPattern(pattern, normalized)
			if err != nil {
				if time.Now().After(deadline) {
					return OutboundDecision{}, context.DeadlineExceeded
				}
				// The pattern could not be evaluated, so the URL cannot be
				// cleared for the IP-check bypass an allow-list match grants.
				// Fail closed like an unresolvable host does below, so the
				// client gets a generic 403 rather than a 500.
				return OutboundDecision{}, refuse(FilterRulePattern, "'%s' cannot handle '%s': %v", pattern.String(), RedactURL(normalized), err)
			}

			if ok {
				allowMatched = true
				break
			}
		}

		if !allowMatched {
			return OutboundDecision{}, refuse(FilterRuleAllowList, "'%s' does not match any expression from the allowed list", RedactURL(normalized))
		}
	}

	err = matchDenyList(normalized, p.DenyList, deadline)
	if err != nil {
		return OutboundDecision{}, err
	}

	if !httpLikeScheme(parsed.Scheme) {
		return OutboundDecision{Bypass: allowMatched}, nil
	}

	host := parsed.Hostname()

	verdict := hostVerdict{excepted: len(p.Deny) == 0}
	if !verdict.excepted {
		if host == "" {
			return OutboundDecision{}, refuse(FilterRuleInvalidURL, "URL %q has no host", RedactURL(rawURL))
		}

		verdict, err = p.judgeHost(host, normalized)
		if err != nil {
			return OutboundDecision{}, err
		}
	}

	var target string
	if p.HostMapping != nil && host != "" {
		port := parsed.Port()
		if port == "" {
			port = defaultPort(parsed.Scheme)
		}

		mappedHost, mappedPort, err := p.HostMapping(host, port)
		if err != nil {
			// A rule that maps the host to nowhere answers like a host that
			// does not resolve.
			return OutboundDecision{}, fmt.Errorf("map '%s' host: %w", RedactURL(normalized), &UnresolvableHostError{Host: host, Err: err})
		}

		if mappedHost != host || mappedPort != port {
			host = mappedHost
			target = net.JoinHostPort(mappedHost, mappedPort)

			err = p.judgeMappedHost(&verdict, host, normalized)
			if err != nil {
				return OutboundDecision{}, err
			}
		}
	}

	// The operator approved the host whatever it resolves to, and no rule is
	// left to judge its addresses. Not resolving it keeps a name that only the
	// environment proxy knows reachable.
	approved := allowMatched || len(p.Deny) > 0 && verdict.excepted && !p.DenyPrivateIPs && !p.DenyPublicIPs
	if approved && !p.judgesAddrs(verdict) {
		return OutboundDecision{Bypass: true, Target: target}, nil
	}

	if host == "" {
		return OutboundDecision{}, refuse(FilterRuleInvalidURL, "URL %q has no host", RedactURL(rawURL))
	}

	addrs, err := resolveHost(ctx, resolver, host, p.DenyPrivateIPs && !allowMatched, p.DenyPublicIPs && !allowMatched)
	if err != nil {
		switch {
		case errors.Is(err, ErrNonPublicIP):
			return OutboundDecision{}, refuse(FilterRulePrivateIP, "'%s' targets a non-public address", RedactURL(normalized))
		case errors.Is(err, ErrPublicIP):
			return OutboundDecision{}, refuse(FilterRulePublicIP, "'%s' targets a public address", RedactURL(normalized))
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			// A cancellation or timeout is not a policy decision; surface it
			// as-is so callers do not report it as a filtered request.
			return OutboundDecision{}, fmt.Errorf("validate '%s' host: %w", RedactURL(normalized), err)
		default:
			// The host could not be resolved, so its address class cannot be
			// verified. Fail closed and treat it as filtered, the same as a
			// host that resolves to a blocked address, so clients get a
			// generic 403 rather than a 500. This also denies alternate IP
			// encodings such as http://2130706433/ that the resolver rejects
			// as a hostname but Chromium would read as a private IP.
			return OutboundDecision{}, fmt.Errorf("validate '%s' host: %w", RedactURL(normalized), &UnresolvableHostError{Host: host, Err: err})
		}
	}

	err = p.judgeAddrs(verdict, addrs, normalized)
	if err != nil {
		return OutboundDecision{}, err
	}

	return OutboundDecision{Pinned: addrs, Target: target}, nil
}

// hostVerdict is what the Deny and DenyExcept rules of an [OutboundPolicy] say
// of a host before its addresses are known.
type hostVerdict struct {
	// excepted is true when the addresses do not matter: a DenyExcept rule
	// matches the host, or nothing is denied.
	excepted bool

	// denied is the Deny rule that matches the host whatever it resolves to,
	// or nil. Only an exception for each of its addresses lets it through.
	denied *OutboundRule
}

// judgeHost judges the host of a URL by its name. It refuses a denied host
// that no exception may cover, so that no lookup leaves for it.
func (p *OutboundPolicy) judgeHost(host, normalized string) (hostVerdict, error) {
	name, err := canonicalHost(host)
	if err != nil {
		// No rule can tell what the name stands for, so fail closed.
		return hostVerdict{}, refuse(FilterRuleInvalidURL, "'%s' has an invalid host: %v", RedactURL(normalized), err)
	}

	if hostRule(p.DenyExcept, name) != nil {
		return hostVerdict{excepted: true}, nil
	}

	verdict := hostVerdict{denied: hostRule(p.Deny, name)}

	return verdict, p.refuseDeniedHost(verdict, normalized)
}

// judgeMappedHost completes verdict with the host [OutboundPolicy.HostMapping]
// sends the request to, which a Deny rule may match too.
func (p *OutboundPolicy) judgeMappedHost(verdict *hostVerdict, host, normalized string) error {
	if verdict.excepted || verdict.denied != nil {
		return nil
	}

	name, err := canonicalHost(host)
	if err != nil {
		return refuse(FilterRuleInvalidURL, "'%s' is mapped to an invalid host: %v", RedactURL(normalized), err)
	}

	verdict.denied = hostRule(p.Deny, name)

	return p.refuseDeniedHost(*verdict, normalized)
}

// refuseDeniedHost refuses a denied host when no exception judges addresses.
func (p *OutboundPolicy) refuseDeniedHost(verdict hostVerdict, normalized string) error {
	if verdict.denied == nil || slices.ContainsFunc(p.DenyExcept, OutboundRule.matchesAddresses) {
		return nil
	}

	return refuseDenied(*verdict.denied, "'%s' is denied by the outbound rule '%s'", RedactURL(normalized), verdict.denied)
}

// judgesAddrs reports whether [OutboundPolicy.judgeAddrs] may refuse the host
// of verdict.
func (p *OutboundPolicy) judgesAddrs(verdict hostVerdict) bool {
	return !verdict.excepted && (verdict.denied != nil || slices.ContainsFunc(p.Deny, OutboundRule.matchesAddresses))
}

// judgeAddrs refuses a host when one of its addresses is denied and no
// exception covers it.
func (p *OutboundPolicy) judgeAddrs(verdict hostVerdict, addrs []netip.Addr, normalized string) error {
	if verdict.excepted {
		return nil
	}

	for _, addr := range addrs {
		denied := verdict.denied
		if denied == nil {
			i := slices.IndexFunc(p.Deny, func(r OutboundRule) bool { return r.deniesAddr(addr) })
			if i == -1 {
				continue
			}
			denied = &p.Deny[i]
		}

		if slices.ContainsFunc(p.DenyExcept, func(r OutboundRule) bool { return r.exceptsAddr(addr) }) {
			continue
		}

		return refuseDenied(*denied, "'%s' targets %s, denied by the outbound rule '%s'", RedactURL(normalized), addr, denied)
	}

	return nil
}

// defaultPort returns the port an http, https, ws, or wss URL without an
// explicit port connects to.
func defaultPort(scheme string) string {
	if scheme == "https" || scheme == "wss" {
		return "443"
	}
	return "80"
}

// normalizeOutboundURL parses rawURL and returns it along with the form the
// allow-list and deny-list match against: scheme and host lowercased, userinfo
// dropped.
func normalizeOutboundURL(rawURL string) (*url.URL, string, error) {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		// [RedactURL] cannot strip the query of a URL that does not parse,
		// so the message leaves the URL out.
		return nil, "", refuse(FilterRuleInvalidURL, "URL cannot be parsed")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = strings.ToLower(parsed.Host)

	// Match on a credential-free form. [url.URL.String] re-emits userinfo
	// between "scheme://" and the host, so keeping it would let any
	// "^https?://<host>" pattern be shifted past its own anchor:
	// http://a@127.0.0.1/ escapes a deny-list anchored on 127\. and
	// http://trusted.example.com@10.0.0.1/ satisfies an allow-list anchored on
	// trusted\.example\.com. The host checks in [OutboundPolicy.Decide] already read
	// [url.URL.Hostname], which ignores userinfo, so only the regex layer was
	// affected. The error strings, which reach operator logs and traces, name
	// the URL through [RedactURL] instead, which also drops its query.
	matchable := *parsed
	matchable.User = nil

	return parsed, matchable.String(), nil
}

// matchDenyList returns an error wrapping [ErrFiltered] when normalized
// matches one of the denyList expressions, or when one of them cannot be
// evaluated.
func matchDenyList(normalized string, denyList []*regexp2.Regexp, deadline time.Time) error {
	for _, pattern := range denyList {
		ok, err := MatchPattern(pattern, normalized)
		if err != nil {
			if time.Now().After(deadline) {
				return context.DeadlineExceeded
			}
			// The pattern could not be evaluated, so the URL cannot be proven
			// to fall outside the deny-list. Fail closed rather than letting a
			// deny-list that never ran pass the request through.
			return refuse(FilterRulePattern, "'%s' cannot handle '%s': %v", pattern.String(), RedactURL(normalized), err)
		}

		if ok {
			return refuse(FilterRuleDenyList, "'%s' matches the expression from the denied list", RedactURL(normalized))
		}
	}

	return nil
}

// FilterDenyList validates rawURL against DenyList alone, with the same
// normalization as [OutboundPolicy.Decide] and without resolving the host. It
// returns an error wrapping [ErrFiltered] when rawURL is denied. Use it where
// only part of a destination is visible, such as the host and port of a CONNECT
// tunnel, and the full [OutboundPolicy.Decide] runs separately.
func (p *OutboundPolicy) FilterDenyList(rawURL string, deadline time.Time) error {
	if !time.Now().Before(deadline) {
		return context.DeadlineExceeded
	}

	_, normalized, err := normalizeOutboundURL(rawURL)
	if err != nil {
		return err
	}

	return matchDenyList(normalized, p.DenyList, deadline)
}

// Filter validates that rawURL is acceptable for an outbound request from
// Gotenberg. Use it before instructing something else to send the request;
// callers that dial themselves need the pins of [OutboundPolicy.Decide].
func (p *OutboundPolicy) Filter(ctx context.Context, rawURL string, deadline time.Time) error {
	_, err := p.Decide(ctx, rawURL, deadline)
	return err
}

// outboundRoundTripper is an [http.RoundTripper] that validates each
// request URL via [OutboundPolicy.Decide] and stashes the resulting
// [OutboundDecision] in the request context so that [secureDialContext]
// can pin the dial or bypass the IP check as appropriate. Because the
// http.Client invokes RoundTrip again for each redirect hop, this also
// re-validates redirect targets without a separate CheckRedirect.
type outboundRoundTripper struct {
	base   http.RoundTripper
	policy OutboundPolicy

	// proxyFunc mirrors the transport's own proxy resolution. It is nil unless
	// the environment proxy is enabled.
	proxyFunc func(*url.URL) (*url.URL, error)
}

// RoundTrip validates req.URL and delegates to the base transport.
func (rt *outboundRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	deadline, ok := req.Context().Deadline()
	if !ok {
		deadline = time.Now().Add(30 * time.Second)
	}

	decision, err := rt.policy.Decide(req.Context(), req.URL.String(), deadline)
	if err != nil {
		// An [http.RoundTripper] closes the body, on errors too.
		if req.Body != nil {
			_ = req.Body.Close()
		}

		return nil, err
	}

	ctx := context.WithValue(req.Context(), outboundDecisionKey{}, decision)

	// A request the proxy will not carry is dialed directly, so it still gets
	// pinned. Without this, enabling the environment proxy would silently drop
	// DNS-rebinding protection for every NO_PROXY host, and for all traffic
	// when no proxy variable is set at all.
	if rt.proxyFunc != nil {
		proxyURL, proxyErr := rt.proxyFunc(req.URL)
		if proxyErr == nil && proxyURL != nil {
			ctx = context.WithValue(ctx, outboundProxiedKey{}, true)
		}
	}

	return rt.base.RoundTrip(req.WithContext(ctx))
}

// NewHttpClient returns an [http.Client] that validates every outbound request
// URL with [OutboundPolicy.Decide] and pins the resulting dial to the resolved
// IPs.
//
// The client re-validates redirect targets automatically because the
// underlying [http.Client] invokes the wrapping [http.RoundTripper] once
// per hop. This closes the redirect-based SSRF bypass that affects raw
// [http.Client] usage when no CheckRedirect is set.
//
// With EnvironmentProxy, dial pinning does not apply to a hop the proxy
// carries, since the proxy owns DNS and egress there; a hop the proxy declines,
// such as a NO_PROXY host, is dialed directly and stays pinned. The validation
// runs either way. See https://github.com/gotenberg/gotenberg/issues/1592.
//
// The clients of a policy that [NewOutboundPolicy] made share their
// connections. A connection kept for a next request goes to an address the
// policy let through, and the policy judges that request's URL again.
func (p *OutboundPolicy) NewHttpClient(timeout time.Duration) *http.Client {
	// A negative timeout means the caller's budget is already spent, which
	// happens when it derives one from a deadline that has passed. [http.Client]
	// treats any non-positive Timeout as no deadline at all, so passing it
	// through would silently produce an unbounded client. Fail closed instead.
	// Zero keeps meaning unbounded: callers that own the connection lifetime
	// themselves pass it deliberately.
	if timeout < 0 {
		timeout = time.Nanosecond
	}

	transport := p.transport
	if transport == nil {
		transport = p.newTransport()
	}

	return &http.Client{Timeout: timeout, Transport: transport}
}

// newTransport returns the transport of [OutboundPolicy.NewHttpClient].
func (p *OutboundPolicy) newTransport() http.RoundTripper {
	base := http.DefaultTransport.(*http.Transport).Clone()

	proxyFunc := p.proxyFunc()
	if proxyFunc != nil {
		base.Proxy = func(req *http.Request) (*url.URL, error) {
			return proxyFunc(req.URL)
		}
		// Only a hop the proxy actually carries skips pinning: there the dial
		// targets the proxy, not the destination, and the proxy owns DNS. A hop
		// the proxy declines is dialed directly and stays pinned.
		base.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if proxied, _ := ctx.Value(outboundProxiedKey{}).(bool); proxied {
				return outboundDialer.DialContext(ctx, network, addr)
			}
			return secureDialContext(ctx, network, addr)
		}
	} else {
		// Default: ignore any proxy environment variables and pin the dial to
		// the IPs resolved during validation, closing the DNS-rebinding
		// window. Clearing Proxy is deliberate: the cloned default transport
		// carries http.ProxyFromEnvironment, which combined with the pinned
		// dialer would connect to the destination IP on the proxy's port.
		base.Proxy = nil
		base.DialContext = secureDialContext
	}

	return &outboundRoundTripper{
		base:      base,
		policy:    *p,
		proxyFunc: proxyFunc,
	}
}

// ClampedBackoff is a [retryablehttp.Backoff] that honors max on every path.
//
// [retryablehttp.DefaultBackoff] returns a Retry-After header from the remote
// verbatim for 429 and 503, and returns it before applying its own max clamp.
// A hostile origin therefore decides how long Gotenberg waits, and the wait is
// not interruptible. Retry-After is still respected here, just never beyond
// the ceiling the caller set.
func ClampedBackoff(min, max time.Duration, attemptNum int, resp *http.Response) time.Duration {
	wait := retryablehttp.DefaultBackoff(min, max, attemptNum, resp)
	if wait > max {
		return max
	}
	if wait < 0 {
		return 0
	}

	return wait
}

// environmentProxyVariables are the variables golang.org/x/net/http/httpproxy
// reads, in the casing precedence it applies.
var environmentProxyVariables = []string{
	"HTTP_PROXY", "http_proxy",
	"HTTPS_PROXY", "https_proxy",
	"ALL_PROXY", "all_proxy",
}

// ValidateEnvironmentProxyVariables checks that every proxy variable currently
// set can be parsed as a proxy URL.
//
// httpproxy discards a parse error and falls back to a direct connection, so an
// operator who mistypes a proxy URL would silently lose the egress path they
// meant to enforce. [NewOutboundPolicy] calls this so that startup fails loudly
// instead.
//
// Values are never included in the error: a proxy URL may carry credentials.
func ValidateEnvironmentProxyVariables() error {
	var err error

	for _, name := range environmentProxyVariables {
		if os.Getenv(name) == "" {
			continue
		}

		if !isUsableProxyURL(os.Getenv(name)) {
			err = errors.Join(err, fmt.Errorf("environment variable %s is not a usable proxy URL; unset it, or set it to a value like 'http://user:password@host:3128'", name))
		}
	}

	return err
}

// isUsableProxyURL mirrors httpproxy's own parsing: a URL with a proxy scheme,
// or anything that becomes one once a scheme is prefixed.
func isUsableProxyURL(value string) bool {
	proxyURL, err := url.Parse(value)
	if err == nil {
		switch proxyURL.Scheme {
		case "http", "https", "socks5", "socks5h":
			return true
		}
	}

	// httpproxy retries bare values such as "host:3128" with a scheme.
	_, err = url.Parse("http://" + value)
	return err == nil
}

// secureDialContext consumes the [OutboundDecision] stashed in ctx by
// [outboundRoundTripper]. When the decision is to bypass (allow-list
// match), it dials directly. When the decision contains pinned IPs, it
// dials each in turn until one connects. When no decision is present
// (the dialer was used outside of [outboundRoundTripper]), it falls back
// to resolving the destination without IP-class checks so that the
// fallback matches the permissive default and operators who need
// restrictions configure them at the caller.
func secureDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("split host:port %q: %w", addr, err)
	}

	if decision, ok := ctx.Value(outboundDecisionKey{}).(OutboundDecision); ok {
		if decision.Bypass {
			return outboundDialer.DialContext(ctx, network, addr)
		}
		if len(decision.Pinned) > 0 {
			return DialPinned(ctx, network, decision.Pinned, port)
		}
	}

	addrs, err := resolveHost(ctx, outboundResolver, host, false, false)
	if err != nil {
		return nil, err
	}
	return DialPinned(ctx, network, addrs, port)
}

// DialPinned dials each addr in turn until one connects, returning the
// first successful connection or the last error. Callers pass the Pinned
// slice from [OutboundDecision] so that the dial targets exactly the IPs
// that [OutboundPolicy.Decide] resolved, preventing DNS rebinding between
// validation and connect.
func DialPinned(ctx context.Context, network string, addrs []netip.Addr, port string) (net.Conn, error) {
	var lastErr error
	for _, a := range addrs {
		conn, err := outboundDialer.DialContext(ctx, network, net.JoinHostPort(a.String(), port))
		if err == nil {
			return conn, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		return nil, errors.New("no addresses to dial")
	}
	return nil, lastErr
}

// DialThroughProxy opens a TCP tunnel to target (a host:port) through the
// proxy at proxyURL, with SOCKS5 for a socks5 or socks5h URL and HTTP CONNECT
// otherwise, authenticating with any credentials embedded in proxyURL. dialProxy
// dials the proxy's own address; callers pass a plain dialer. Chromium and
// soffice cannot authenticate to a proxy themselves, so Gotenberg performs the
// handshake on their behalf. The returned connection carries the raw tunnel for
// the caller to splice with the client. See https://github.com/gotenberg/gotenberg/issues/1592.
func DialThroughProxy(ctx context.Context, proxyURL *url.URL, target string, dialProxy func(ctx context.Context, network, addr string) (net.Conn, error)) (net.Conn, error) {
	if proxyURL.Scheme == "socks5" || proxyURL.Scheme == "socks5h" {
		return dialThroughSOCKS(ctx, proxyURL, target, dialProxy)
	}

	conn, err := dialProxy(ctx, "tcp", proxyHostPort(proxyURL))
	if err != nil {
		return nil, fmt.Errorf("dial proxy: %w", err)
	}

	if proxyURL.Scheme == "https" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname()})
		err = tlsConn.HandshakeContext(ctx)
		if err != nil {
			_ = conn.Close()
			return nil, fmt.Errorf("TLS handshake with proxy: %w", err)
		}
		conn = tlsConn
	}

	// Bound the CONNECT handshake by the request deadline; cleared once the
	// tunnel is established so splicing manages its own lifetime.
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}

	connectReq := &http.Request{
		Method: http.MethodConnect,
		URL:    &url.URL{Opaque: target},
		Host:   target,
		Header: make(http.Header),
	}
	if user := proxyURL.User; user != nil {
		password, _ := user.Password()
		connectReq.Header.Set("Proxy-Authorization", proxyAuthHeader(user.Username(), password))
	}

	err = connectReq.Write(conn)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("write CONNECT to proxy: %w", err)
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, connectReq)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("read CONNECT response from proxy: %w", err)
	}
	// A CONNECT response carries no body; discard defensively.
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("proxy refused CONNECT to %q with status %d", target, resp.StatusCode)
	}

	_ = conn.SetDeadline(time.Time{})

	// The reader may hold bytes the proxy sent right after the response;
	// overlay it so those tunnel bytes are not lost when splicing.
	return &bufferedConn{Conn: conn, r: br}, nil
}

// dialThroughSOCKS is [DialThroughProxy] for a SOCKS5 proxy. The proxy resolves
// the target for both schemes, as it does with net/http.
func dialThroughSOCKS(ctx context.Context, proxyURL *url.URL, target string, dialProxy func(ctx context.Context, network, addr string) (net.Conn, error)) (net.Conn, error) {
	var auth *proxy.Auth
	if user := proxyURL.User; user != nil {
		password, _ := user.Password()
		auth = &proxy.Auth{User: user.Username(), Password: password}
	}

	// Splicing needs the half-close of the connection to the proxy, which the
	// one the dialer returns hides. The handshake leaves no byte behind.
	var tunnel net.Conn
	forward := contextDialerFunc(func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialProxy(ctx, network, addr)
		tunnel = conn

		return conn, err
	})

	dialer, err := proxy.SOCKS5("tcp", proxyHostPort(proxyURL), auth, forward)
	if err != nil {
		return nil, fmt.Errorf("create SOCKS dialer: %w", err)
	}

	// The dialer bounds the handshake by the deadline of ctx, and clears it.
	_, err = dialer.(proxy.ContextDialer).DialContext(ctx, "tcp", target)
	if err != nil {
		return nil, fmt.Errorf("dial through SOCKS proxy: %w", err)
	}

	return tunnel, nil
}

// contextDialerFunc makes a dial function a [proxy.ContextDialer].
type contextDialerFunc func(ctx context.Context, network, addr string) (net.Conn, error)

// Dial implements [proxy.Dialer].
func (f contextDialerFunc) Dial(network, addr string) (net.Conn, error) {
	return f(context.Background(), network, addr)
}

// DialContext implements [proxy.ContextDialer].
func (f contextDialerFunc) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return f(ctx, network, addr)
}

// proxyHostPort returns proxyURL's host:port, defaulting the port from the
// scheme when the URL omits it.
func proxyHostPort(proxyURL *url.URL) string {
	port := proxyURL.Port()
	if port == "" {
		switch proxyURL.Scheme {
		case "https":
			port = "443"
		case "socks5", "socks5h":
			port = "1080"
		default:
			port = "80"
		}
	}
	return net.JoinHostPort(proxyURL.Hostname(), port)
}

// proxyAuthHeader builds a Basic Proxy-Authorization header value.
func proxyAuthHeader(username, password string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(username+":"+password))
}

// bufferedConn overlays a [bufio.Reader] on a [net.Conn] so that bytes
// buffered while reading a proxy's CONNECT response are not lost when the
// tunnel is spliced.
type bufferedConn struct {
	net.Conn
	r *bufio.Reader
}

func (c *bufferedConn) Read(b []byte) (int, error) {
	return c.r.Read(b)
}

// CloseWrite half-closes the underlying connection. Embedding [net.Conn] hides
// the method, so a CONNECT splice over this connection could never signal EOF
// to the upstream and both sides waited for the other until a timeout.
func (c *bufferedConn) CloseWrite() error {
	cw, ok := c.Conn.(interface{ CloseWrite() error })
	if !ok {
		return fmt.Errorf("underlying %T does not support half-close", c.Conn)
	}
	return cw.CloseWrite()
}
