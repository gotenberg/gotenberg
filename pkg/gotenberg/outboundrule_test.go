package gotenberg

import (
	"net/netip"
	"testing"
)

func TestParseOutboundRule(t *testing.T) {
	for _, tc := range []struct {
		value string
		// want is the normalized rule, or empty when the value is refused.
		want string
		kind outboundRuleKind
	}{
		{value: "private", want: "private", kind: outboundRulePrivate},
		{value: " Private ", want: "private", kind: outboundRulePrivate},
		{value: "PUBLIC", want: "public", kind: outboundRulePublic},
		{value: "all", want: "all", kind: outboundRuleAll},

		{value: "minio.internal", want: "minio.internal", kind: outboundRuleHost},
		{value: "MinIO.Internal.", want: "minio.internal", kind: outboundRuleHost},
		{value: "localhost", want: "localhost", kind: outboundRuleHost},
		{value: "my_service-1", want: "my_service-1", kind: outboundRuleHost},
		{value: "bücher.example", want: "xn--bcher-kva.example", kind: outboundRuleHost},
		{value: "BÜCHER.example.", want: "xn--bcher-kva.example", kind: outboundRuleHost},
		{value: "1password.com", want: "1password.com", kind: outboundRuleHost},

		{value: ".corp.example", want: ".corp.example", kind: outboundRuleSuffix},
		{value: ".Corp.Example.", want: ".corp.example", kind: outboundRuleSuffix},
		{value: ".bücher.example", want: ".xn--bcher-kva.example", kind: outboundRuleSuffix},

		{value: "10.0.0.5", want: "10.0.0.5", kind: outboundRuleRange},
		{value: "10.0.0.0/8", want: "10.0.0.0/8", kind: outboundRuleRange},
		{value: "0.0.0.0/0", want: "0.0.0.0/0", kind: outboundRuleRange},
		{value: "FD00::5", want: "fd00::5", kind: outboundRuleRange},
		{value: "fd00::/8", want: "fd00::/8", kind: outboundRuleRange},
		{value: "::/0", want: "::/0", kind: outboundRuleRange},
		{value: "::ffff:10.0.0.5", want: "10.0.0.5", kind: outboundRuleRange},
		{value: "::ffff:10.0.0.0/104", want: "10.0.0.0/8", kind: outboundRuleRange},

		{value: ""},
		{value: "  "},
		{value: "."},
		{value: ".."},
		{value: "a..b"},
		{value: "..corp.example"},
		{value: "http://minio.internal"},
		{value: "https://minio.internal/"},
		{value: "//minio.internal"},
		{value: "minio.internal/path"},
		{value: "minio.internal:9000"},
		{value: "10.0.0.5:9000"},
		{value: "[fd00::5]"},
		{value: "[fd00::5]:9000"},
		{value: "user@minio.internal"},
		{value: "*"},
		{value: "*.corp.example"},
		{value: "minio?"},
		{value: "^https://"},
		{value: "private public"},
		// Mistyped addresses must not pass for hosts that never match.
		{value: "10.0.0"},
		{value: "10.0.0.256"},
		{value: "10.0.0.0/33"},
		{value: "10.0.0.0/"},
		{value: "10.0.0.5/8"},
		{value: "fd00::1/8"},
		{value: "fd00::zz"},
		{value: "fe80::1%eth0"},
		{value: "0x7f.0x1"},
		{value: "2130706433"},
		{value: ".10"},
		// Keywords in disguise.
		{value: "all."},
		{value: ".private"},
		{value: "ａｌｌ"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			rule, err := ParseOutboundRule(tc.value)
			if tc.want == "" {
				if err == nil {
					t.Fatalf("ParseOutboundRule(%q) = %v, want an error", tc.value, rule)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseOutboundRule(%q): %v", tc.value, err)
			}
			if rule.String() != tc.want || rule.kind != tc.kind {
				t.Fatalf("ParseOutboundRule(%q) = %q of kind %d, want %q of kind %d", tc.value, rule, rule.kind, tc.want, tc.kind)
			}
		})
	}
}

func TestOutboundRule_Host(t *testing.T) {
	for _, tc := range []struct {
		rule, host string
		want       bool
	}{
		{"all", "anything.example", true},
		{"minio.internal", "minio.internal", true},
		{"minio.internal", "MINIO.Internal.", true},
		{"minio.internal", "a.minio.internal", false},
		{"minio.internal", "minio.internal.attacker.example", false},
		{"minio.internal", "xminio.internal", false},
		{".corp.example", "a.corp.example", true},
		{".corp.example", "a.b.corp.example.", true},
		{".corp.example", "corp.example", false},
		{".corp.example", "notcorp.example", false},
		{".corp.example", "a.corp.example.attacker.example", false},
		{"bücher.example", "xn--bcher-kva.example", true},
		{"bücher.example", "bücher.example", true},
		{"minio.internal", "ｍinio。internal", true},
		{"private", "localhost", false},
		{"10.0.0.0/8", "10.0.0.1", false},
	} {
		t.Run(tc.rule+" "+tc.host, func(t *testing.T) {
			host, err := canonicalHost(tc.host)
			if err != nil {
				t.Fatalf("canonicalHost(%q): %v", tc.host, err)
			}
			if got := mustRules(t, tc.rule)[0].matchesHost(host); got != tc.want {
				t.Fatalf("%q matches %q = %t, want %t", tc.rule, tc.host, got, tc.want)
			}
		})
	}
}

// A denied address must not slip through in another notation, and an exception
// must not cover more than what it names.
func TestOutboundRule_Addr(t *testing.T) {
	for _, tc := range []struct {
		rule, addr     string
		denies, covers bool
	}{
		{"private", "10.0.0.1", true, true},
		{"private", "127.0.0.1", true, true},
		{"private", "169.254.169.254", true, true},
		{"private", "100.100.100.200", true, true},
		{"private", "0.0.0.0", true, true},
		{"private", "::1", true, true},
		{"private", "fd00::1", true, true},
		{"private", "fe80::1%eth0", true, true},
		{"private", "::ffff:10.0.0.1", true, true},
		{"private", "1.1.1.1", false, false},
		{"private", "::ffff:1.1.1.1", false, false},
		{"private", "2606:4700:4700::1111", false, false},
		// Not public, but a gateway may carry them to a public destination.
		{"private", "64:ff9b::a00:1", true, true},
		{"private", "64:ff9b::101:101", true, false},
		{"private", "2002:101:101::", true, false},

		{"public", "1.1.1.1", true, true},
		{"public", "::ffff:1.1.1.1", true, true},
		{"public", "2606:4700:4700::1111", true, true},
		{"public", "10.0.0.1", false, false},
		{"public", "::ffff:10.0.0.1", false, false},
		{"public", "::1", false, false},
		{"public", "::", false, false},
		{"public", "64:ff9b::a00:1", false, false},
		{"public", "64:ff9b::101:101", true, false},
		{"public", "64:ff9b:1::101:101", true, false},
		{"public", "64:ff9b:1:101:1:100::", true, false},
		{"public", "2002:101:101::", true, false},
		{"public", "::101:101", true, false},
		{"public", "2001:0:101:101::", true, false},
		// Teredo inverts the client address: 1.1.1.1.
		{"public", "2001::fefe:fefe", true, false},

		{"10.0.0.0/8", "10.1.2.3", true, true},
		{"10.0.0.0/8", "11.0.0.1", false, false},
		{"10.0.0.0/8", "::ffff:10.1.2.3", true, true},
		{"10.0.0.0/8", "64:ff9b::a01:203", true, false},
		{"10.0.0.0/8", "64:ff9b:1::a01:203", true, false},
		{"10.0.0.0/8", "2002:a01:203::1", true, false},
		{"10.0.0.0/8", "::a01:203", true, false},
		{"10.0.0.5", "10.0.0.5", true, true},
		{"10.0.0.5", "10.0.0.6", false, false},
		{"fd00::/8", "fd00::1", true, true},
		{"fd00::/8", "fd00::1%eth0", true, true},
		{"fd00::/8", "fe80::1", false, false},
		{"64:ff9b::/96", "64:ff9b::a00:1", true, true},
		// An IPv6 range does not except the IPv4 address behind a mapped one.
		{"::/0", "::ffff:10.0.0.1", true, false},
		{"::/0", "10.0.0.1", false, false},
	} {
		t.Run(tc.rule+" "+tc.addr, func(t *testing.T) {
			rule, addr := mustRules(t, tc.rule)[0], netip.MustParseAddr(tc.addr)

			if got := rule.deniesAddr(addr); got != tc.denies {
				t.Errorf("%q denies %s = %t, want %t", tc.rule, addr, got, tc.denies)
			}
			if got := rule.exceptsAddr(addr); got != tc.covers {
				t.Errorf("%q excepts %s = %t, want %t", tc.rule, addr, got, tc.covers)
			}
		})
	}
}

// mustRules parses values with [ParseOutboundRule].
func mustRules(t *testing.T, values ...string) []OutboundRule {
	t.Helper()

	rules := make([]OutboundRule, 0, len(values))
	for _, value := range values {
		rule, err := ParseOutboundRule(value)
		if err != nil {
			t.Fatalf("ParseOutboundRule(%q): %v", value, err)
		}
		rules = append(rules, rule)
	}

	return rules
}
