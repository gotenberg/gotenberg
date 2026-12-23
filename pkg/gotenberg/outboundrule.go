package gotenberg

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"golang.org/x/net/idna"
)

// outboundRuleForms lists what [ParseOutboundRule] accepts, for the messages
// that refuse anything else.
const outboundRuleForms = "'private', 'public', 'all', a host ('minio.internal'), a suffix for every name below a domain ('.corp.example'), an IP address ('10.0.0.5', 'fd00::5') or a CIDR range ('10.0.0.0/8', 'fd00::/8')"

type outboundRuleKind int

const (
	outboundRulePrivate outboundRuleKind = iota
	outboundRulePublic
	outboundRuleAll
	outboundRuleHost
	outboundRuleSuffix
	outboundRuleRange
)

// OutboundRule is one value of --outbound-deny (OUTBOUND_DENY),
// --outbound-deny-except (OUTBOUND_DENY_EXCEPT) or their module counterparts.
// See [ParseOutboundRule].
type OutboundRule struct {
	kind outboundRuleKind

	// name is the host of a host rule, or the suffix of a suffix rule with its
	// leading dot, as [canonicalHost] writes it.
	name string

	// prefix holds the addresses of a range rule. An IP address is a range of
	// one.
	prefix netip.Prefix
}

// ParseOutboundRule parses a value of an outbound rule flag:
//
//   - "private" and "public" match an address by its class, see [IsPublicIP].
//   - "all" matches everything.
//   - "minio.internal" matches this host alone.
//   - ".corp.example" matches every name below corp.example, not corp.example
//     itself.
//   - "10.0.0.5" and "10.0.0.0/8" match addresses, IPv4 or IPv6.
//
// It ignores the case, surrounding spaces and a trailing dot, and converts an
// internationalized name to its ASCII form.
func ParseOutboundRule(value string) (OutboundRule, error) {
	trimmed := strings.ToLower(strings.TrimSpace(value))

	switch trimmed {
	case "":
		return OutboundRule{}, errors.New("the value is empty")
	case "private":
		return OutboundRule{kind: outboundRulePrivate}, nil
	case "public":
		return OutboundRule{kind: outboundRulePublic}, nil
	case "all":
		return OutboundRule{kind: outboundRuleAll}, nil
	}

	addr, err := netip.ParseAddr(trimmed)
	if err == nil {
		if addr.Zone() != "" {
			return OutboundRule{}, errors.New("an address must not name a zone")
		}
		addr = addr.Unmap()

		return OutboundRule{kind: outboundRuleRange, prefix: netip.PrefixFrom(addr, addr.BitLen())}, nil
	}

	prefix, err := netip.ParsePrefix(trimmed)
	if err == nil {
		if prefix != prefix.Masked() {
			// Not masked in silence: as an exception, 10.0.0.5/8 would open far
			// more than the address its author wrote.
			return OutboundRule{}, fmt.Errorf("the range starts at %s", prefix.Masked())
		}
		if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), prefix.Bits()-96)
		}

		return OutboundRule{kind: outboundRuleRange, prefix: prefix}, nil
	}

	name, isSuffix := strings.CutPrefix(trimmed, ".")
	name, err = canonicalHost(name)
	if err != nil {
		return OutboundRule{}, err
	}

	err = validateHostRule(name)
	if err != nil {
		return OutboundRule{}, err
	}

	if isSuffix {
		return OutboundRule{kind: outboundRuleSuffix, name: "." + name}, nil
	}

	return OutboundRule{kind: outboundRuleHost, name: name}, nil
}

// validateHostRule refuses what no host may be: a URL, a host with a port, a
// wildcard, or a mistyped address, which would otherwise pass for a host that
// never matches.
func validateHostRule(name string) error {
	switch name {
	case "private", "public", "all":
		return fmt.Errorf("%q is a keyword, not a host", name)
	}

	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' && r != '.' {
			return fmt.Errorf("a host must not contain %q", r)
		}
	}

	last := name[strings.LastIndexByte(name, '.')+1:]
	if strings.Trim(last, "0123456789") == "" || strings.HasPrefix(last, "0x") {
		return errors.New("the value is neither a valid IP address nor a host")
	}

	return nil
}

// canonicalHost returns the form hosts are compared in: ASCII, lowercase and
// without the trailing dot of a fully qualified name. Non-ASCII names go
// through the same IDNA profile as net/http, so that a rule judges the name a
// request is sent to.
func canonicalHost(host string) (string, error) {
	for i := range len(host) {
		if host[i] < 0x80 {
			continue
		}

		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", fmt.Errorf("convert the host to ASCII: %w", err)
		}
		host = ascii

		break
	}

	host = strings.TrimSuffix(strings.ToLower(host), ".")

	if host == "" || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") || strings.Contains(host, "..") {
		return "", errors.New("the host has an empty label")
	}

	return host, nil
}

// String returns the rule as its flag accepts it.
func (r OutboundRule) String() string {
	switch r.kind {
	case outboundRulePrivate:
		return "private"
	case outboundRulePublic:
		return "public"
	case outboundRuleAll:
		return "all"
	case outboundRuleRange:
		if r.prefix.IsSingleIP() {
			return r.prefix.Addr().String()
		}

		return r.prefix.String()
	case outboundRuleHost, outboundRuleSuffix:
		return r.name
	default:
		return ""
	}
}

// matchesHost reports whether the rule matches host, from [canonicalHost],
// whatever addresses it resolves to.
func (r OutboundRule) matchesHost(host string) bool {
	switch r.kind {
	case outboundRuleAll:
		return true
	case outboundRuleHost:
		return host == r.name
	case outboundRuleSuffix:
		return strings.HasSuffix(host, r.name)
	case outboundRulePrivate, outboundRulePublic, outboundRuleRange:
		return false
	default:
		return false
	}
}

// matchesAddresses reports whether the rule judges addresses, so that a host
// must be resolved to know.
func (r OutboundRule) matchesAddresses() bool {
	return r.kind == outboundRulePrivate || r.kind == outboundRulePublic || r.kind == outboundRuleRange
}

// deniesAddr reports whether the rule, as a deny value, matches addr. An
// address that carries an IPv4 destination, see [embeddedIPv4], is judged on
// both: behind a NAT64 gateway, 64:ff9b::a00:1 reaches 10.0.0.1.
func (r OutboundRule) deniesAddr(addr netip.Addr) bool {
	mapped := addr.WithZone("")
	addr = mapped.Unmap()

	switch r.kind {
	case outboundRulePrivate:
		return !IsPublicIP(addr)
	case outboundRulePublic:
		return IsPublicIP(addr) || embedsPublicIPv4(addr)
	case outboundRuleRange:
		// mapped counts for a range wide enough to hold IPv4-mapped addresses,
		// such as ::/0.
		if r.prefix.Contains(addr) || r.prefix.Contains(mapped) {
			return true
		}
		for _, embedded := range embeddedIPv4(addr) {
			if r.prefix.Contains(embedded) {
				return true
			}
		}

		return false
	case outboundRuleAll, outboundRuleHost, outboundRuleSuffix:
		return false
	default:
		return false
	}
}

// exceptsAddr reports whether the rule, as an exception, covers addr. Where an
// address carries an IPv4 destination, it is stricter than
// [OutboundRule.deniesAddr]: a range must hold the address itself, and
// "private" does not cover a gateway's address for a public destination.
func (r OutboundRule) exceptsAddr(addr netip.Addr) bool {
	addr = addr.WithZone("").Unmap()

	switch r.kind {
	case outboundRulePrivate:
		return !IsPublicIP(addr) && !embedsPublicIPv4(addr)
	case outboundRulePublic:
		return IsPublicIP(addr)
	case outboundRuleRange:
		return r.prefix.Contains(addr)
	case outboundRuleAll, outboundRuleHost, outboundRuleSuffix:
		return false
	default:
		return false
	}
}

// embedsPublicIPv4 reports whether addr may carry a public IPv4 destination.
func embedsPublicIPv4(addr netip.Addr) bool {
	for _, embedded := range embeddedIPv4(addr) {
		if IsPublicIP(embedded) {
			return true
		}
	}

	return false
}

// The IPv6 prefixes whose addresses carry an IPv4 destination. See
// [nonPublicIPv6Prefixes].
var (
	sixToFourPrefix      = netip.MustParsePrefix("2002::/16")
	teredoPrefix         = netip.MustParsePrefix("2001::/32")
	nat64Prefix          = netip.MustParsePrefix("64:ff9b::/96")
	nat64LocalPrefix     = netip.MustParsePrefix("64:ff9b:1::/48")
	ipv4CompatiblePrefix = netip.MustParsePrefix("::/96")
)

// embeddedIPv4 returns the IPv4 destinations a tunnel or a translator may read
// in addr, or nothing when addr carries none. The local-use NAT64 prefix does
// not say where the address sits, so each layout of RFC 6052 section 2.2 that
// fits it counts.
func embeddedIPv4(addr netip.Addr) []netip.Addr {
	if !addr.Is6() {
		return nil
	}

	b := addr.As16()
	at := func(i, j, k, l int) netip.Addr {
		return netip.AddrFrom4([4]byte{b[i], b[j], b[k], b[l]})
	}

	switch {
	case sixToFourPrefix.Contains(addr):
		return []netip.Addr{at(2, 3, 4, 5)}
	case teredoPrefix.Contains(addr):
		// The server, then the client, whose bits are inverted (RFC 4380
		// section 4).
		return []netip.Addr{
			at(4, 5, 6, 7),
			netip.AddrFrom4([4]byte{^b[12], ^b[13], ^b[14], ^b[15]}),
		}
	case nat64Prefix.Contains(addr), ipv4CompatiblePrefix.Contains(addr):
		return []netip.Addr{at(12, 13, 14, 15)}
	case nat64LocalPrefix.Contains(addr):
		return []netip.Addr{at(6, 7, 9, 10), at(7, 9, 10, 11), at(9, 10, 11, 12), at(12, 13, 14, 15)}
	default:
		return nil
	}
}
