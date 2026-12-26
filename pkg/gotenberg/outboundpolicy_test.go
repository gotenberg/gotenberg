package gotenberg

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dlclark/regexp2/v2"
	flag "github.com/spf13/pflag"
)

// stubHosts resolves the hosts of the policy tests, and counts the lookups.
func stubHosts(t *testing.T, lookups *atomic.Int32) {
	t.Helper()

	withStubResolver(t, func(host string) ([]netip.Addr, error) {
		lookups.Add(1)

		switch strings.TrimSuffix(host, ".") {
		case "minio.internal", "a.corp.example", "corp.example", "xn--bcher-kva.example":
			return mustAddrs(t, "10.0.0.5"), nil
		case "public.example":
			return mustAddrs(t, "1.1.1.1"), nil
		case "mixed.example":
			return mustAddrs(t, "1.1.1.1", "10.0.0.5"), nil
		case "two.internal":
			return mustAddrs(t, "10.0.0.5", "192.168.0.5"), nil
		case "nat64.example":
			return mustAddrs(t, "64:ff9b::a00:5"), nil
		}

		return nil, errors.New("no such host")
	})
}

func TestOutboundPolicy_Decide_Deny(t *testing.T) {
	re := func(pattern string) []*regexp2.Regexp {
		return []*regexp2.Regexp{regexp2.MustCompile(pattern, regexp2.None)}
	}

	for _, tc := range []struct {
		scenario     string
		deny, except []string
		old          OutboundPolicy
		url          string
		// rule is the rule that refuses the URL, or empty when it passes.
		rule  string
		value string
		// noLookup tells the host must not be resolved.
		noLookup bool
		// bypass tells the URL passes without its addresses being judged.
		bypass bool
	}{
		{scenario: "nothing denied", url: "http://minio.internal/"},
		{scenario: "private address", deny: []string{"private"}, url: "http://minio.internal/", rule: FilterRuleOutboundDeny, value: "private"},
		{scenario: "public address under private", deny: []string{"private"}, url: "https://public.example/"},
		{scenario: "one private address among others", deny: []string{"private"}, url: "https://mixed.example/", rule: FilterRuleOutboundDeny, value: "private"},
		{scenario: "public address", deny: []string{"public"}, url: "https://public.example/", rule: FilterRuleOutboundDeny, value: "public"},
		{scenario: "private address under public", deny: []string{"public"}, url: "https://minio.internal/"},
		{scenario: "IP literal", deny: []string{"private"}, url: "http://127.0.0.1:9999/", rule: FilterRuleOutboundDeny, value: "private", noLookup: true},
		{scenario: "IPv4-mapped literal", deny: []string{"10.0.0.0/8"}, url: "http://[::ffff:10.0.0.5]/", rule: FilterRuleOutboundDeny, value: "10.0.0.0/8", noLookup: true},
		{scenario: "zoned literal", deny: []string{"private"}, url: "http://[fe80::1%25eth0]/", rule: FilterRuleOutboundDeny, value: "private", noLookup: true},
		{scenario: "address literal under a host rule", deny: []string{"minio.internal"}, url: "http://10.0.0.5/", noLookup: true},
		{scenario: "IPv6 literal under all", deny: []string{"all"}, url: "http://[2606:4700::1111]/", rule: FilterRuleOutboundDeny, value: "all", noLookup: true},
		{scenario: "userinfo does not hide the host", deny: []string{"private"}, url: "http://public.example@10.0.0.5/", rule: FilterRuleOutboundDeny, value: "private", noLookup: true},
		{scenario: "NAT64 address of a denied range", deny: []string{"10.0.0.0/8"}, url: "https://nat64.example/", rule: FilterRuleOutboundDeny, value: "10.0.0.0/8"},
		{scenario: "address range", deny: []string{"10.0.0.0/8"}, url: "https://minio.internal/", rule: FilterRuleOutboundDeny, value: "10.0.0.0/8"},
		{scenario: "other address range", deny: []string{"192.168.0.0/16"}, url: "https://minio.internal/"},
		{scenario: "WebSocket", deny: []string{"private"}, url: "ws://minio.internal/ws", rule: FilterRuleOutboundDeny, value: "private"},
		{scenario: "unresolvable host", deny: []string{"private"}, url: "https://nope.example/", rule: FilterRuleUnresolvableHost},

		{scenario: "host", deny: []string{"minio.internal"}, url: "http://MINIO.internal./", rule: FilterRuleOutboundDeny, value: "minio.internal", noLookup: true},
		{scenario: "internationalized host", deny: []string{"bücher.example"}, url: "http://xn--bcher-kva.example/", rule: FilterRuleOutboundDeny, value: "xn--bcher-kva.example", noLookup: true},
		{scenario: "suffix", deny: []string{".corp.example"}, url: "http://a.corp.example/", rule: FilterRuleOutboundDeny, value: ".corp.example", noLookup: true},
		{scenario: "suffix spares the domain", deny: []string{".corp.example"}, url: "http://corp.example/"},
		{scenario: "all", deny: []string{"all"}, url: "https://public.example/", rule: FilterRuleOutboundDeny, value: "all", noLookup: true},
		{scenario: "all with a host exception for another host", deny: []string{"all"}, except: []string{"minio.internal", ".corp.example"}, url: "https://public.example/", rule: FilterRuleOutboundDeny, value: "all", noLookup: true},
		{scenario: "host with an empty label", deny: []string{"minio.internal"}, url: "http://minio.internal../", rule: FilterRuleInvalidURL, noLookup: true},
		{scenario: "host that has no ASCII form", deny: []string{"minio.internal"}, url: "http://a\u200d.example/", rule: FilterRuleInvalidURL, noLookup: true},

		{scenario: "host exception", deny: []string{"private"}, except: []string{"minio.internal"}, url: "http://minio.internal/", noLookup: true, bypass: true},
		{scenario: "host exception with a trailing dot", deny: []string{"all"}, except: []string{"minio.internal"}, url: "http://minio.internal./", noLookup: true, bypass: true},
		{scenario: "host exception spares no lookalike", deny: []string{"private"}, except: []string{"minio.internal"}, url: "http://a.corp.example/", rule: FilterRuleOutboundDeny, value: "private"},
		{scenario: "suffix exception", deny: []string{"all"}, except: []string{".corp.example"}, url: "http://a.corp.example/", noLookup: true, bypass: true},
		{scenario: "exception wins over the same host", deny: []string{"minio.internal"}, except: []string{"minio.internal"}, url: "http://minio.internal/", noLookup: true, bypass: true},
		{scenario: "host exception for a name only a proxy resolves", deny: []string{"all"}, except: []string{"nope.example"}, url: "https://nope.example/", noLookup: true, bypass: true},
		{scenario: "address exception", deny: []string{"private"}, except: []string{"10.0.0.0/24"}, url: "http://minio.internal/"},
		{scenario: "address exception for a literal", deny: []string{"all"}, except: []string{"10.0.0.5"}, url: "http://10.0.0.5/", noLookup: true},
		{scenario: "address exception under all", deny: []string{"all"}, except: []string{"10.0.0.5"}, url: "http://minio.internal/"},
		{scenario: "address exception under a host", deny: []string{"minio.internal"}, except: []string{"private"}, url: "http://minio.internal/"},
		{scenario: "address exception for one of two addresses", deny: []string{"private"}, except: []string{"10.0.0.5"}, url: "http://two.internal/", rule: FilterRuleOutboundDeny, value: "private"},
		{scenario: "address exceptions for each address", deny: []string{"private"}, except: []string{"10.0.0.5", "192.168.0.5"}, url: "http://two.internal/"},
		{scenario: "address exception next to an address nothing denies", deny: []string{"private"}, except: []string{"10.0.0.5"}, url: "http://mixed.example/"},
		{scenario: "address exception under all needs every address", deny: []string{"all"}, except: []string{"10.0.0.5"}, url: "http://mixed.example/", rule: FilterRuleOutboundDeny, value: "all"},
		{scenario: "class exception under all", deny: []string{"all"}, except: []string{"private"}, url: "http://public.example/", rule: FilterRuleOutboundDeny, value: "all"},

		{scenario: "uploaded file", deny: []string{"all"}, url: "file:///tmp/work/logo.png", noLookup: true},
		{scenario: "data URL", deny: []string{"all"}, url: "data:text/plain,hi", noLookup: true},

		{scenario: "old allow-list match does not skip deny", deny: []string{"private"}, old: OutboundPolicy{AllowList: re(".+")}, url: "http://minio.internal/", rule: FilterRuleOutboundDeny, value: "private"},
		{scenario: "old allow-list match still skips the old IP check", deny: []string{"10.0.0.6"}, old: OutboundPolicy{AllowList: re(".+"), DenyPrivateIPs: true}, url: "http://minio.internal/"},
		{scenario: "old allow-list match with a host rule for another host", deny: []string{"public.example"}, old: OutboundPolicy{AllowList: re(".+"), DenyPrivateIPs: true}, url: "http://minio.internal/", noLookup: true, bypass: true},
		{scenario: "old allow-list match with an address rule under a host exception", deny: []string{"private"}, except: []string{"minio.internal"}, old: OutboundPolicy{AllowList: re(".+"), DenyPrivateIPs: true}, url: "http://minio.internal/", noLookup: true, bypass: true},
		{scenario: "old allow-list match with an address exception that misses a denied host", deny: []string{"minio.internal"}, except: []string{"192.168.0.0/16"}, old: OutboundPolicy{AllowList: re(".+")}, url: "http://minio.internal/", rule: FilterRuleOutboundDeny, value: "minio.internal"},
		{scenario: "no host under all", deny: []string{"all"}, old: OutboundPolicy{AllowList: re(".+")}, url: "http:///path", rule: FilterRuleInvalidURL, noLookup: true},
		{scenario: "old allow-list still refuses an excepted host", deny: []string{"all"}, except: []string{"minio.internal"}, old: OutboundPolicy{AllowList: re("^https://cdn")}, url: "http://minio.internal/", rule: FilterRuleAllowList, noLookup: true},
		{scenario: "old deny-list still refuses an excepted host", deny: []string{"all"}, except: []string{"minio.internal"}, old: OutboundPolicy{DenyList: re("^http://minio")}, url: "http://minio.internal/", rule: FilterRuleDenyList, noLookup: true},
		{scenario: "old private check still refuses an excepted host", deny: []string{"all"}, except: []string{"minio.internal"}, old: OutboundPolicy{DenyPrivateIPs: true}, url: "http://minio.internal/", rule: FilterRulePrivateIP},
		{scenario: "old public check still refuses an excepted host", deny: []string{"all"}, except: []string{"all"}, old: OutboundPolicy{DenyPublicIPs: true}, url: "http://public.example/", rule: FilterRulePublicIP},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			var lookups atomic.Int32
			stubHosts(t, &lookups)

			policy := tc.old
			policy.Deny, policy.DenyExcept = mustRules(t, tc.deny...), mustRules(t, tc.except...)

			decision, err := policy.Decide(context.Background(), tc.url, time.Now().Add(5*time.Second))

			if got := FilterRule(err); got != tc.rule {
				t.Fatalf("Decide = %+v, %v, refused by %q, want %q", decision, err, got, tc.rule)
			}
			if tc.rule != "" && !errors.Is(err, ErrFiltered) {
				t.Errorf("error %v does not match ErrFiltered", err)
			}

			var refusal *refusalError
			if errors.As(err, &refusal) && refusal.value != tc.value {
				t.Errorf("refused by the value %q, want %q", refusal.value, tc.value)
			}

			if tc.noLookup && lookups.Load() > 0 {
				t.Errorf("%d lookups, want none", lookups.Load())
			}

			// A request whose addresses were judged connects to those.
			web := strings.HasPrefix(tc.url, "http")
			if err == nil && web && (decision.Bypass != tc.bypass || (len(decision.Pinned) == 0) != tc.bypass) {
				t.Errorf("decision = %+v, want bypass %t, and pinned addresses without it", decision, tc.bypass)
			}
		})
	}
}

// Host mapping, such as --chromium-host-resolver-rules, must not carry a
// request to a denied destination under another name.
func TestOutboundPolicy_Decide_DenyMappedHost(t *testing.T) {
	mapping := func(host, port string) (string, string, error) {
		switch host {
		case "alias.example":
			return "minio.internal", port, nil
		case "literal.example":
			return "10.0.0.5", port, nil
		case "gone.example":
			return "", "", errors.New("mapped to NOTFOUND")
		}
		return host, port, nil
	}

	for _, tc := range []struct {
		scenario     string
		deny, except []string
		url          string
		rule         string
	}{
		{scenario: "address of the mapped host", deny: []string{"private"}, url: "http://alias.example/", rule: FilterRuleOutboundDeny},
		{scenario: "mapped address", deny: []string{"10.0.0.0/8"}, url: "http://literal.example/", rule: FilterRuleOutboundDeny},
		{scenario: "name of the mapped host", deny: []string{"minio.internal"}, url: "http://alias.example/", rule: FilterRuleOutboundDeny},
		{scenario: "name of the URL", deny: []string{"alias.example"}, url: "http://alias.example/", rule: FilterRuleOutboundDeny},
		{scenario: "exception for the URL", deny: []string{"private"}, except: []string{"alias.example"}, url: "http://alias.example/"},
		{scenario: "exception for the mapped host alone", deny: []string{"all"}, except: []string{"minio.internal"}, url: "http://alias.example/", rule: FilterRuleOutboundDeny},
		{scenario: "exception for the mapped address", deny: []string{"private"}, except: []string{"10.0.0.5"}, url: "http://alias.example/"},
		{scenario: "denied before the mapping", deny: []string{"all"}, url: "http://gone.example/", rule: FilterRuleOutboundDeny},
		{scenario: "mapped to nowhere", deny: []string{"private"}, url: "http://gone.example/", rule: FilterRuleUnresolvableHost},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			stubHosts(t, new(atomic.Int32))

			policy := OutboundPolicy{Deny: mustRules(t, tc.deny...), DenyExcept: mustRules(t, tc.except...), HostMapping: mapping}

			_, err := policy.Decide(context.Background(), tc.url, time.Now().Add(5*time.Second))
			if got := FilterRule(err); got != tc.rule {
				t.Fatalf("Decide: %v, refused by %q, want %q", err, got, tc.rule)
			}
		})
	}
}

// loopbackServer starts a server and returns its port with the count of the
// requests it received.
func loopbackServer(t *testing.T, handler http.HandlerFunc) (string, *atomic.Int32) {
	t.Helper()

	hits := new(atomic.Int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)

	_, port, err := net.SplitHostPort(srv.Listener.Addr().String())
	if err != nil {
		t.Fatalf("split address: %v", err)
	}

	return port, hits
}

func TestOutboundPolicy_NewHttpClient_DenyRedirect(t *testing.T) {
	port, hits := loopbackServer(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, "http://denied.example:"+r.URL.Query().Get("port")+"/secret", http.StatusFound)
		}
	})

	withStubResolver(t, func(string) ([]netip.Addr, error) { return mustAddrs(t, "127.0.0.1"), nil })

	policy := OutboundPolicy{
		AllowList:  []*regexp2.Regexp{regexp2.MustCompile(".+", regexp2.None)},
		Deny:       mustRules(t, "private"),
		DenyExcept: mustRules(t, "localhost"),
	}

	resp, err := policy.NewHttpClient(5 * time.Second).Get("http://localhost:" + port + "/redirect?port=" + port)
	if err == nil {
		_ = resp.Body.Close()
	}
	if FilterRule(err) != FilterRuleOutboundDeny {
		t.Fatalf("error = %v, want the redirect refused by the deny rules", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("%d requests reached the server, want the first hop only", hits.Load())
	}
}

// A name that resolves to an allowed address when judged and to a denied one
// afterwards must be dialed at the address that was judged, by the HTTP client
// and by the converters' proxy, even when an old allow-list matches the host.
func TestOutboundPolicy_DenyPinsAgainstRebinding(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		policy   OutboundPolicy
	}{
		{scenario: "address rule", policy: OutboundPolicy{Deny: mustRules(t, "private"), DenyExcept: mustRules(t, "127.0.0.1")}},
		{scenario: "old allow-list", policy: OutboundPolicy{
			AllowList: []*regexp2.Regexp{regexp2.MustCompile(".+", regexp2.None)},
			Deny:      mustRules(t, "10.0.0.0/8"),
		}},
	} {
		for _, through := range []string{"client", "proxy"} {
			t.Run(tc.scenario+" "+through, func(t *testing.T) {
				port, hits := loopbackServer(t, func(http.ResponseWriter, *http.Request) {})

				// The second answer has nothing listening: reaching the server
				// proves that the first one was dialed.
				var lookups atomic.Int32
				withStubResolver(t, func(string) ([]netip.Addr, error) {
					if lookups.Add(1) == 1 {
						return mustAddrs(t, "127.0.0.1"), nil
					}
					return mustAddrs(t, "10.255.255.1"), nil
				})

				client := tc.policy.NewHttpClient(5 * time.Second)
				if through == "proxy" {
					proxyURL := mustParseURL(t, newProxyForTest(t, NewOutboundProxy(OutboundProxyOptions{Policy: tc.policy})))
					client = &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(proxyURL)}}
				}

				resp, err := client.Get("http://rebind.example:" + port + "/")
				if err != nil {
					t.Fatalf("GET: %v", err)
				}
				_ = resp.Body.Close()

				if resp.StatusCode != http.StatusOK || hits.Load() != 1 || lookups.Load() != 1 {
					t.Fatalf("status %d, %d requests, %d lookups, want 200, 1 and 1", resp.StatusCode, hits.Load(), lookups.Load())
				}
			})
		}
	}
}

// A CONNECT tunnel only shows its host and port, which is all the deny rules
// need.
func TestOutboundProxy_DecideTunnel_Deny(t *testing.T) {
	for _, tc := range []struct {
		deny, except []string
		hostport     string
		refused      bool
	}{
		{deny: []string{"private"}, hostport: "minio.internal:443", refused: true},
		{deny: []string{"private"}, hostport: "[::1]:443", refused: true},
		{deny: []string{"private"}, hostport: "public.example:443"},
		{deny: []string{"private"}, except: []string{"minio.internal"}, hostport: "minio.internal:8443"},
		{deny: []string{"all"}, hostport: "public.example:80", refused: true},
		{deny: []string{".corp.example"}, hostport: "a.corp.example:443", refused: true},
	} {
		t.Run(strings.Join(tc.deny, ",")+" "+tc.hostport, func(t *testing.T) {
			stubHosts(t, new(atomic.Int32))

			p := NewOutboundProxy(OutboundProxyOptions{Policy: OutboundPolicy{
				AllowList:  []*regexp2.Regexp{regexp2.MustCompile(".+", regexp2.None)},
				Deny:       mustRules(t, tc.deny...),
				DenyExcept: mustRules(t, tc.except...),
			}})

			_, err := p.DecideTunnel(context.Background(), tc.hostport, time.Now().Add(5*time.Second))
			if got := FilterRule(err) == FilterRuleOutboundDeny; got != tc.refused {
				t.Fatalf("DecideTunnel(%q): %v, want refused: %t", tc.hostport, err, tc.refused)
			}
		})
	}
}

// The environment proxy resolves the host itself, so the policy still judges
// it before the request leaves for the proxy.
func TestOutboundPolicy_NewHttpClient_DenyBeforeEnvironmentProxy(t *testing.T) {
	port, hits := loopbackServer(t, func(http.ResponseWriter, *http.Request) {})

	for _, name := range environmentProxyVariables {
		t.Setenv(name, "")
	}
	t.Setenv("NO_PROXY", "")
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:"+port)

	stubHosts(t, new(atomic.Int32))

	policy := OutboundPolicy{Deny: mustRules(t, "private"), EnvironmentProxy: true}
	client := policy.NewHttpClient(5 * time.Second)

	resp, err := client.Get("http://minio.internal/")
	if err == nil {
		_ = resp.Body.Close()
	}
	if FilterRule(err) != FilterRuleOutboundDeny || hits.Load() != 0 {
		t.Fatalf("error = %v with %d requests to the proxy, want a refusal and none", err, hits.Load())
	}

	resp, err = client.Get("http://public.example/")
	if err != nil {
		t.Fatalf("GET through the proxy: %v", err)
	}
	_ = resp.Body.Close()
	if hits.Load() != 1 {
		t.Fatalf("%d requests to the proxy, want 1", hits.Load())
	}
}

func TestLogOutboundRefusal_Deny(t *testing.T) {
	var records []slog.Record
	stubHosts(t, new(atomic.Int32))

	policy := OutboundPolicy{Deny: mustRules(t, "10.0.0.0/8")}
	err := policy.Filter(context.Background(), "https://minio.internal/?token=secret", time.Now().Add(5*time.Second))

	LogOutboundRefusal(context.Background(), slog.New(recordingHandler{records: &records}), "refused", "https://minio.internal/?token=secret", err)

	attrs := map[string]string{}
	records[0].Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.String()
		return true
	})
	if attrs["rule"] != FilterRuleOutboundDeny || attrs["value"] != "10.0.0.0/8" || attrs["url"] != "https://minio.internal/" {
		t.Fatalf("attrs = %v, want the rule, its value and the redacted URL", attrs)
	}
}

// outboundTestFlags returns the flags of a module named "foo", with its own
// outbound flags when own, after args and the environment.
func outboundTestFlags(t *testing.T, own bool, args ...string) *ParsedFlags {
	t.Helper()

	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	AddOutboundFlags(fs)
	fs.StringSlice("foo-allow-list", []string{}, "")
	fs.StringSlice("foo-deny-list", []string{}, "")
	fs.Bool("foo-deny-private-ips", false, "")
	fs.Bool("foo-deny-public-ips", false, "")
	fs.Bool("foo-enable-environment-proxy", false, "")
	if own {
		AddModuleOutboundFlags(fs, "foo", "the foo requests")
		fs.StringSlice("bar-outbound-deny", nil, "")
	} else {
		DeprecateModuleOutboundFlags(fs, "foo")
	}

	err := fs.Parse(args)
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}
	err = ApplyEnvOverrides(fs)
	if err != nil {
		t.Fatalf("apply environment: %v", err)
	}

	return &ParsedFlags{FlagSet: fs}
}

func TestNewOutboundPolicy(t *testing.T) {
	for _, name := range environmentProxyVariables {
		t.Setenv(name, "")
	}

	for _, tc := range []struct {
		scenario string
		args     []string
		env      map[string]string
		// sharedOnly drops the module's own outbound flags.
		sharedOnly   bool
		deny, except string
		proxy        bool
		// errs lists what the error names, when one is expected.
		errs []string
	}{
		{scenario: "defaults"},
		{scenario: "shared", args: []string{"--outbound-deny=private,.corp.example"}, deny: "private .corp.example"},
		{scenario: "repeated", args: []string{"--outbound-deny=private", "--outbound-deny=10.0.0.0/8"}, deny: "private 10.0.0.0/8"},
		{
			scenario: "the module adds to the shared values",
			args:     []string{"--outbound-deny=private", "--outbound-deny-except=a.example", "--foo-outbound-deny=public", "--foo-outbound-deny-except=b.example"},
			deny:     "private public", except: "a.example b.example",
		},
		{scenario: "shared deny, module exception", args: []string{"--outbound-deny=all", "--foo-outbound-deny-except=b.example"}, deny: "all", except: "b.example"},
		{scenario: "module without its own flags", args: []string{"--outbound-deny=all"}, sharedOnly: true, deny: "all"},
		{scenario: "environment", env: map[string]string{"OUTBOUND_DENY": "private, 10.0.0.0/8", "FOO_OUTBOUND_DENY_EXCEPT": "Minio.Internal."}, deny: "private 10.0.0.0/8", except: "minio.internal"},
		{scenario: "empty variable", env: map[string]string{"OUTBOUND_DENY": "", "OUTBOUND_DENY_EXCEPT": ""}},
		{scenario: "empty flag", args: []string{"--outbound-deny="}},

		{scenario: "bad value", args: []string{"--outbound-deny=https://minio.internal"}, errs: []string{"--outbound-deny (OUTBOUND_DENY)", "'https://minio.internal'", "'private'", "CIDR"}},
		{scenario: "bad module value", env: map[string]string{"FOO_OUTBOUND_DENY": "*.corp.example"}, errs: []string{"--foo-outbound-deny (FOO_OUTBOUND_DENY)", "'*.corp.example'"}},
		{scenario: "bad exception", args: []string{"--outbound-deny=all", "--outbound-deny-except=minio.internal:9000"}, errs: []string{"--outbound-deny-except (OUTBOUND_DENY_EXCEPT)", "'minio.internal:9000'"}},
		{scenario: "every bad value", args: []string{"--outbound-deny=*", "--foo-outbound-deny-except=a:1"}, errs: []string{"'*'", "'a:1'"}},
		{scenario: "empty item", env: map[string]string{"OUTBOUND_DENY": "private,"}, errs: []string{"''", "OUTBOUND_DENY", "empty"}},
		{scenario: "empty item on the command line", args: []string{"--outbound-deny=private,,public"}, errs: []string{"''", "empty"}},
		{scenario: "unmasked range", args: []string{"--outbound-deny=10.0.0.5/8"}, errs: []string{"10.0.0.0/8"}},

		{scenario: "exception without deny", args: []string{"--outbound-deny-except=minio.internal"}, errs: []string{"minio.internal", "OUTBOUND_DENY", "FOO_OUTBOUND_DENY"}},
		{scenario: "module exception without deny", args: []string{"--foo-outbound-deny-except=minio.internal"}, errs: []string{"FOO_OUTBOUND_DENY_EXCEPT"}},
		{scenario: "exception for another module", args: []string{"--bar-outbound-deny=private", "--outbound-deny-except=minio.internal"}},
		{scenario: "module exception with another module's deny", args: []string{"--bar-outbound-deny=private", "--foo-outbound-deny-except=minio.internal"}, errs: []string{"nothing is denied"}},
		{scenario: "exception without deny but old rules", args: []string{"--foo-deny-private-ips", "--outbound-deny-except=minio.internal"}, errs: []string{"nothing is denied"}},

		{scenario: "shared proxy", args: []string{"--outbound-enable-environment-proxy"}, proxy: true},
		{scenario: "old proxy flag", args: []string{"--foo-enable-environment-proxy"}, proxy: true},
		{scenario: "shared proxy on, old flag off", args: []string{"--outbound-enable-environment-proxy", "--foo-enable-environment-proxy=false"}, proxy: true},
		{scenario: "unusable shared proxy", args: []string{"--outbound-enable-environment-proxy"}, env: map[string]string{"HTTPS_PROXY": "://%zz"}, errs: []string{"--outbound-enable-environment-proxy (OUTBOUND_ENABLE_ENVIRONMENT_PROXY)", "HTTPS_PROXY"}},
		{scenario: "unusable proxy with the old flag", args: []string{"--foo-enable-environment-proxy"}, env: map[string]string{"HTTPS_PROXY": "://%zz"}, errs: []string{"--foo-enable-environment-proxy (FOO_ENABLE_ENVIRONMENT_PROXY)", "HTTPS_PROXY"}},
		{scenario: "unusable proxy nobody asked for", env: map[string]string{"HTTPS_PROXY": "://%zz"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			for name, value := range tc.env {
				t.Setenv(name, value)
			}

			policy, err := NewOutboundPolicy(outboundTestFlags(t, !tc.sharedOnly, tc.args...), "foo")
			if len(tc.errs) > 0 {
				if err == nil {
					t.Fatalf("policy = %+v, want an error", policy)
				}
				for _, want := range tc.errs {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error %q does not name %q", err, want)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("NewOutboundPolicy: %v", err)
			}

			join := func(rules []OutboundRule) string {
				values := make([]string, 0, len(rules))
				for _, rule := range rules {
					values = append(values, rule.String())
				}
				return strings.Join(values, " ")
			}
			if join(policy.Deny) != tc.deny || join(policy.DenyExcept) != tc.except || policy.EnvironmentProxy != tc.proxy {
				t.Fatalf("deny %q, except %q, proxy %t, want %q, %q, %t", join(policy.Deny), join(policy.DenyExcept), policy.EnvironmentProxy, tc.deny, tc.except, tc.proxy)
			}
		})
	}
}

func TestNewOutboundPolicy_OldFlags(t *testing.T) {
	policy, err := NewOutboundPolicy(outboundTestFlags(t, true, "--foo-allow-list=^a", "--foo-deny-list=^b", "--foo-deny-private-ips", "--foo-deny-public-ips"), "foo")
	if err != nil {
		t.Fatalf("NewOutboundPolicy: %v", err)
	}
	if len(policy.AllowList) != 1 || policy.AllowList[0].String() != "^a" || len(policy.DenyList) != 1 || policy.DenyList[0].String() != "^b" || !policy.DenyPrivateIPs || !policy.DenyPublicIPs {
		t.Fatalf("policy = %+v, want every old flag in it", policy)
	}
}

func TestNewOutboundPolicy_Others(t *testing.T) {
	private, public := netip.MustParseAddr("10.0.0.5"), netip.MustParseAddr("93.184.215.14")

	flags := func(args ...string) *ParsedFlags {
		fs := flag.NewFlagSet("tests", flag.ContinueOnError)
		AddOutboundFlags(fs)
		for _, prefix := range []string{"foo", "bar"} {
			fs.StringSlice(prefix+"-allow-list", []string{}, "")
			fs.StringSlice(prefix+"-deny-list", []string{}, "")
			fs.Bool(prefix+"-deny-private-ips", false, "")
			fs.Bool(prefix+"-deny-public-ips", false, "")
			fs.Bool(prefix+"-enable-environment-proxy", false, "")
			AddModuleOutboundFlags(fs, prefix, "the requests")
		}

		err := fs.Parse(args)
		if err != nil {
			t.Fatalf("parse flags: %v", err)
		}

		return &ParsedFlags{FlagSet: fs}
	}

	for _, tc := range []struct {
		scenario string
		args     []string
		// inside and outside tell whether the host with a private address
		// and the one with a public address are refused.
		inside, outside bool
		unrestricted    bool
	}{
		{scenario: "none set", unrestricted: true},
		{scenario: "shared", args: []string{"--outbound-deny=private"}, inside: true},
		{scenario: "shared with its exception", args: []string{"--outbound-deny=private", "--outbound-deny-except=inside.example"}},
		{scenario: "old flag of the first", args: []string{"--foo-deny-private-ips"}, inside: true},
		{scenario: "old flag of the second", args: []string{"--bar-deny-private-ips"}, inside: true},
		{scenario: "current flag of the first", args: []string{"--foo-outbound-deny=private"}, inside: true},
		{scenario: "current flag of the second", args: []string{"--bar-outbound-deny=private"}, inside: true},
		{scenario: "both add up", args: []string{"--foo-deny-private-ips", "--bar-outbound-deny=public"}, inside: true, outside: true},
		{scenario: "an allow-list opens its own filter alone", args: []string{"--foo-deny-private-ips", "--bar-allow-list=.+"}, inside: true},
		{scenario: "an allow-list opens its own filter", args: []string{"--foo-deny-private-ips", "--foo-allow-list=.+"}},
		{scenario: "both allow-lists must match", args: []string{"--foo-allow-list=inside", "--bar-allow-list=outside"}, inside: true, outside: true},
		{scenario: "an exception opens its own filter alone", args: []string{"--foo-outbound-deny=private", "--bar-outbound-deny=private", "--bar-outbound-deny-except=inside.example"}, inside: true},
		{scenario: "an exception opens its own filter", args: []string{"--foo-outbound-deny=private", "--foo-outbound-deny-except=inside.example"}},
		{scenario: "shared exception, denied by one", args: []string{"--foo-outbound-deny=private", "--outbound-deny-except=inside.example"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			lookups := 0
			withStubResolver(t, func(host string) ([]netip.Addr, error) {
				lookups++
				if host == "inside.example" {
					return []netip.Addr{private}, nil
				}
				return []netip.Addr{public}, nil
			})

			policy, err := NewOutboundPolicy(flags(tc.args...), "convert", "foo", "bar", "absent")
			if err != nil {
				t.Fatalf("NewOutboundPolicy: %v", err)
			}
			if policy.RestrictsNetwork() == tc.unrestricted {
				t.Errorf("RestrictsNetwork = %t", policy.RestrictsNetwork())
			}

			for url, refused := range map[string]bool{"http://inside.example/a": tc.inside, "http://outside.example/a": tc.outside} {
				lookups = 0
				_, err = policy.Decide(t.Context(), url, time.Now().Add(time.Minute))
				if errors.Is(err, ErrFiltered) != refused || (err != nil) != refused {
					t.Errorf("%s: %v, want refused %t", url, err, refused)
				}
				if lookups > 1 {
					t.Errorf("%s: %d lookups, want one at most", url, lookups)
				}
			}
		})
	}

	t.Run("pinned as soon as one policy judged the addresses", func(t *testing.T) {
		withStubResolver(t, func(string) ([]netip.Addr, error) { return []netip.Addr{public}, nil })
		policy, err := NewOutboundPolicy(flags("--foo-deny-private-ips", "--bar-allow-list=.+"), "convert", "foo", "bar")
		if err != nil {
			t.Fatal(err)
		}
		decision, err := policy.Decide(t.Context(), "http://outside.example/", time.Now().Add(time.Minute))
		if err != nil || decision.Bypass || !slices.Equal(decision.Pinned, []netip.Addr{public}) {
			t.Errorf("decision = %+v, %v", decision, err)
		}
	})

	t.Run("environment proxy", func(t *testing.T) {
		for _, name := range environmentProxyVariables {
			t.Setenv(name, "")
		}
		policy, err := NewOutboundPolicy(flags("--bar-enable-environment-proxy"), "convert", "foo", "bar")
		if err != nil || !policy.EnvironmentProxy {
			t.Errorf("EnvironmentProxy = %t, %v", policy.EnvironmentProxy, err)
		}
	})
}

func TestOutboundPolicy_NoEnvironmentProxyByDefault(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:3128")

	policy := OutboundPolicy{}
	if policy.proxyFunc() != nil {
		t.Fatal("proxyFunc is set, want the environment ignored without EnvironmentProxy")
	}

	policy.EnvironmentProxy = true
	proxyURL, err := policy.proxyFunc()(&url.URL{Scheme: "http", Host: "public.example"})
	if err != nil || proxyURL == nil || proxyURL.Host != "proxy.invalid:3128" {
		t.Fatalf("proxy = %v, %v, want the one of HTTP_PROXY", proxyURL, err)
	}
}
