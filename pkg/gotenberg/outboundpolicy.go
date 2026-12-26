package gotenberg

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/dlclark/regexp2/v2"
	flag "github.com/spf13/pflag"
	"golang.org/x/net/http/httpproxy"
)

// The flags every outbound request answers to. A module adds its own values
// under its prefix, see [AddModuleOutboundFlags].
const (
	outboundDenyFlag             = "outbound-deny"
	outboundDenyExceptFlag       = "outbound-deny-except"
	outboundEnvironmentProxyFlag = "outbound-enable-environment-proxy"
)

// OutboundPolicy decides which outbound requests a module may send, where they
// connect, and through which proxy. The zero value refuses nothing.
//
// A URL must pass two sets of rules: the regular expressions and IP classes of
// the deprecated module flags (AllowList, DenyList, DenyPrivateIPs,
// DenyPublicIPs), and Deny with DenyExcept. [OutboundPolicy.Decide] gives the
// semantics.
//
// A module builds its policy with [NewOutboundPolicy] and sends every request
// through it: [OutboundPolicy.NewHttpClient] for the ones Gotenberg sends
// itself, [NewOutboundProxy] for the ones a converter sends.
type OutboundPolicy struct {
	// AllowList, when not empty, refuses the URLs none of its expressions
	// match. A match skips DenyPrivateIPs and DenyPublicIPs, never Deny.
	AllowList []*regexp2.Regexp

	// DenyList refuses the URLs one of its expressions matches.
	DenyList []*regexp2.Regexp

	// DenyPrivateIPs refuses hosts that resolve to a non-public address
	// (loopback, RFC1918, link-local, unique-local, multicast, unspecified).
	DenyPrivateIPs bool

	// DenyPublicIPs refuses hosts that resolve to a public address.
	DenyPublicIPs bool

	// Deny refuses the hosts and addresses one of its rules matches.
	Deny []OutboundRule

	// DenyExcept lets through what Deny would refuse.
	DenyExcept []OutboundRule

	// EnvironmentProxy sends the requests the rules let through to the proxy
	// that the standard HTTP_PROXY, HTTPS_PROXY and NO_PROXY variables name,
	// credentials included.
	EnvironmentProxy bool

	// HostMapping, unless nil, sends a host elsewhere. It applies after
	// AllowList and DenyList ran, so that the address rules and the returned
	// [OutboundDecision] concern the address the request connects to.
	HostMapping HostMapping

	// others are the policies a request must pass on top of this one.
	others []OutboundPolicy

	// transport carries the requests of every client of the policy, so that
	// they share their connections. [NewOutboundPolicy] builds it last: a
	// change to the policy after that does not reach it.
	transport http.RoundTripper
}

// AddOutboundFlags adds the outbound flags that every module shares to fs.
func AddOutboundFlags(fs *flag.FlagSet) {
	fs.StringSlice(outboundDenyFlag, []string{}, "Refuse the requests Gotenberg sends to these destinations: private (every host that resolves to a non-public address), public, all, a host such as minio.internal, a suffix such as .corp.example for every name below it, an IP address or a CIDR range - supports multiple values. It covers Chromium, LibreOffice, the /forms/convert routes, webhooks, downloadFrom and timestamp authorities, never the files uploaded with a request. Enable private on deployments that accept untrusted input to mitigate SSRF against internal services")
	fs.StringSlice(outboundDenyExceptFlag, []string{}, "Let these destinations through "+FlagAndEnvVar(outboundDenyFlag)+", with the same values - supports multiple values. An exception wins over what is denied. A host is let through whatever it resolves to; an address or a range must cover every denied address of the host")
	fs.Bool(outboundEnvironmentProxyFlag, false, "Route the requests Gotenberg sends through the proxy defined by the standard HTTP_PROXY, HTTPS_PROXY, and NO_PROXY variables, including credentials. The proxy resolves each host again after Gotenberg checked its addresses, so enforce the address rules on the proxy too")
}

// AddModuleOutboundFlags adds the outbound flags of one module to fs, under
// prefix, and deprecates the older ones it already registered there, see
// [DeprecateModuleOutboundFlags]. requests names what the module sends, such
// as "the webhook requests".
func AddModuleOutboundFlags(fs *flag.FlagSet, prefix, requests string) {
	deny, except := prefix+"-"+outboundDenyFlag, prefix+"-"+outboundDenyExceptFlag

	fs.StringSlice(deny, []string{}, fmt.Sprintf("Refuse %s to these destinations, on top of %s, with the same values - supports multiple values", requests, FlagAndEnvVar(outboundDenyFlag)))
	fs.StringSlice(except, []string{}, fmt.Sprintf("Let %s to these destinations through %s and %s, on top of %s, with the same values - supports multiple values", requests, FlagAndEnvVar(outboundDenyFlag), FlagAndEnvVar(deny), FlagAndEnvVar(outboundDenyExceptFlag)))

	DeprecateModuleOutboundFlags(fs, prefix)
}

// DeprecateModuleOutboundFlags deprecates the allow-list, deny-list,
// deny-private-ips, deny-public-ips and enable-environment-proxy flags fs
// holds under prefix. The replacements it names include the module's own flags
// when fs holds them.
func DeprecateModuleOutboundFlags(fs *flag.FlagSet, prefix string) {
	replacement := func(name, value string) string {
		text := FlagAndEnvVar(name)
		if fs.Lookup(prefix+"-"+name) != nil {
			text += " or " + FlagAndEnvVar(prefix+"-"+name)
		}
		if value != "" {
			text += " with the value '" + value + "'"
		}

		return text
	}

	DeprecateFlag(fs, prefix+"-allow-list", replacement(outboundDenyFlag, "all")+", and list the destinations to allow in "+replacement(outboundDenyExceptFlag, ""))
	DeprecateFlag(fs, prefix+"-deny-list", replacement(outboundDenyFlag, ""))
	DeprecateFlag(fs, prefix+"-deny-private-ips", replacement(outboundDenyFlag, "private"))
	DeprecateFlag(fs, prefix+"-deny-public-ips", replacement(outboundDenyFlag, "public"))
	DeprecateFlag(fs, prefix+"-enable-environment-proxy", FlagAndEnvVar(outboundEnvironmentProxyFlag))
}

// NewOutboundPolicy returns the policy of the module whose flags start with
// prefix, from the shared flags ([AddOutboundFlags]) and its own, if it has any.
// The module's deny and except values add to the shared ones.
//
// others names the prefixes of the modules whose policies a request must pass
// too, where their flags are registered: a module that does what these already
// did names them, so that the instances their flags protect stay protected.
// Each policy judges the request on its own: what one lets through, another may
// refuse.
//
// It returns an error naming the flag and its environment variable for a list
// entry that is no regular expression, for a value that [ParseOutboundRule]
// refuses, for an exception without anything to except from, and for an
// environment proxy whose variables are not usable, see
// [ValidateEnvironmentProxyVariables].
func NewOutboundPolicy(flags *ParsedFlags, prefix string, others ...string) (OutboundPolicy, error) {
	var policy OutboundPolicy
	proxyFlags := []string{outboundEnvironmentProxyFlag}

	// A module older than the shared flags has these, all deprecated.
	if flags.Lookup(prefix+"-allow-list") != nil {
		allowList, allowErr := flags.RegexpSlice(prefix + "-allow-list")
		denyList, denyListErr := flags.RegexpSlice(prefix + "-deny-list")
		err := errors.Join(allowErr, denyListErr)
		if err != nil {
			return OutboundPolicy{}, err
		}

		policy.AllowList, policy.DenyList = allowList, denyList
		policy.DenyPrivateIPs = flags.MustBool(prefix + "-deny-private-ips")
		policy.DenyPublicIPs = flags.MustBool(prefix + "-deny-public-ips")
		proxyFlags = append(proxyFlags, prefix+"-enable-environment-proxy")
	}

	// Timestamp authorities and conversions only answer to the shared flags.
	denyFlags, exceptFlags := []string{outboundDenyFlag}, []string{outboundDenyExceptFlag}
	if flags.Lookup(prefix+"-"+outboundDenyFlag) != nil {
		denyFlags = append(denyFlags, prefix+"-"+outboundDenyFlag)
		exceptFlags = append(exceptFlags, prefix+"-"+outboundDenyExceptFlag)
	}

	deny, denyErr := outboundRules(flags, denyFlags)
	except, exceptErr := outboundRules(flags, exceptFlags)
	err := errors.Join(denyErr, exceptErr)
	if err != nil {
		return OutboundPolicy{}, err
	}

	if len(except) > 0 && len(deny) == 0 {
		// A shared exception may be there for another module.
		own, _ := outboundRules(flags, exceptFlags[1:])
		if len(own) > 0 || !flags.deniesOutbound() {
			return OutboundPolicy{}, fmt.Errorf("%s lets '%s' through, but nothing is denied; set %s, or unset the exception", orFlags(exceptFlags), except[0], orFlags(denyFlags))
		}
		except = nil
	}

	policy.Deny, policy.DenyExcept = deny, except

	for _, name := range proxyFlags {
		if !flags.MustBool(name) {
			continue
		}
		policy.EnvironmentProxy = true

		err := ValidateEnvironmentProxyVariables()
		if err != nil {
			return OutboundPolicy{}, fmt.Errorf("%s is set: %w", FlagAndEnvVar(name), err)
		}
	}

	for _, name := range others {
		if flags.Lookup(name+"-"+outboundDenyFlag) == nil {
			continue
		}

		other, err := NewOutboundPolicy(flags, name)
		if err != nil {
			return OutboundPolicy{}, err
		}
		policy.EnvironmentProxy = policy.EnvironmentProxy || other.EnvironmentProxy
		policy.others = append(policy.others, other)
	}

	policy.transport = policy.newTransport()

	return policy, nil
}

// deniesOutbound reports whether the shared deny flag or the one of a module
// has a value.
func (f *ParsedFlags) deniesOutbound() bool {
	denies := false
	f.VisitAll(func(fl *flag.Flag) {
		if fl.Name != outboundDenyFlag && !strings.HasSuffix(fl.Name, "-"+outboundDenyFlag) {
			return
		}
		values := f.MustStringSlice(fl.Name)
		denies = denies || slices.ContainsFunc(values, func(value string) bool { return value != "" })
	})

	return denies
}

// outboundRules parses the values of the flags given by names, in order.
func outboundRules(flags *ParsedFlags, names []string) ([]OutboundRule, error) {
	var (
		rules []OutboundRule
		err   error
	)

	for _, name := range names {
		values := flags.MustStringSlice(name)
		if len(values) == 1 && values[0] == "" {
			// An environment variable set to nothing, as "--name=" on the
			// command line: no value rather than an empty one.
			continue
		}

		for _, value := range values {
			rule, ruleErr := ParseOutboundRule(value)
			if ruleErr != nil {
				err = errors.Join(err, fmt.Errorf("invalid value '%s' for %s: %w; use %s", value, FlagAndEnvVar(name), ruleErr, outboundRuleForms))
				continue
			}
			rules = append(rules, rule)
		}
	}

	return rules, err
}

// orFlags names flags as alternatives.
func orFlags(names []string) string {
	var text strings.Builder
	text.WriteString(FlagAndEnvVar(names[0]))
	for _, name := range names[1:] {
		text.WriteString(" or " + FlagAndEnvVar(name))
	}

	return text.String()
}

// RestrictsNetwork reports whether the policy can refuse a network URL.
// localPatterns are the DenyList expressions that only refuse local URLs, such
// as file: ones, and do not count.
func (p *OutboundPolicy) RestrictsNetwork(localPatterns ...string) bool {
	if p.DenyPrivateIPs || p.DenyPublicIPs || len(p.AllowList) > 0 || len(p.Deny) > 0 {
		return true
	}

	return slices.ContainsFunc(p.DenyList, func(pattern *regexp2.Regexp) bool {
		return !slices.Contains(localPatterns, pattern.String())
	}) || slices.ContainsFunc(p.others, func(other OutboundPolicy) bool {
		return other.RestrictsNetwork(localPatterns...)
	})
}

// proxyFunc returns the function that picks the proxy of a URL, or nil when
// EnvironmentProxy is off. It reads the environment now, rather than once per
// process as http.ProxyFromEnvironment does.
func (p *OutboundPolicy) proxyFunc() func(*url.URL) (*url.URL, error) {
	if !p.EnvironmentProxy {
		return nil
	}

	return httpproxy.FromEnvironment().ProxyFunc()
}

// hostRule returns the first of rules that matches host, from
// [canonicalHost], whatever it resolves to, or nil.
func hostRule(rules []OutboundRule, host string) *OutboundRule {
	i := slices.IndexFunc(rules, func(r OutboundRule) bool { return r.matchesHost(host) })
	if i == -1 {
		return nil
	}

	return &rules[i]
}
