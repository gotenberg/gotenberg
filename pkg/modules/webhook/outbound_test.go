package webhook

import (
	"net/http"
	"strings"
	"testing"

	"github.com/labstack/echo/v5"
	flag "github.com/spf13/pflag"

	"github.com/gotenberg/gotenberg/v9/pkg/gotenberg"
	"github.com/gotenberg/gotenberg/v9/pkg/modules/api"
)

// provisionWebhook provisions the module from args, on top of its defaults, as
// the entry point does.
func provisionWebhook(t *testing.T, args ...string) (*Webhook, error) {
	t.Helper()

	mod := new(Webhook)

	fs := flag.NewFlagSet("tests", flag.ContinueOnError)
	gotenberg.AddOutboundFlags(fs)
	fs.AddFlagSet(mod.Descriptor().FlagSet)

	err := fs.Parse(args)
	if err != nil {
		t.Fatalf("parse flags: %v", err)
	}

	return mod, mod.Provision(gotenberg.NewContext(gotenberg.ParsedFlags{FlagSet: fs}, nil))
}

func TestWebhook_Provision_OutboundPolicy(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		args     []string
		refused  bool
	}{
		{scenario: "defaults"},
		{scenario: "shared deny", args: []string{"--outbound-deny=private"}, refused: true},
		{scenario: "own deny", args: []string{"--webhook-outbound-deny=127.0.0.0/8"}, refused: true},
		{scenario: "own exception", args: []string{"--outbound-deny=all", "--webhook-outbound-deny-except=127.0.0.1"}},
		{scenario: "deprecated flag", args: []string{"--webhook-deny-private-ips"}, refused: true},
		{scenario: "deprecated allow-list with a deny", args: []string{"--webhook-allow-list=.+", "--outbound-deny=private"}, refused: true},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			w, err := provisionWebhook(t, tc.args...)
			if err != nil {
				t.Fatalf("provision: %v", err)
			}

			// The method is wrong on purpose: a webhook URL the policy lets
			// through ends there rather than in a delivery.
			c, _, cancel := newWebhookContext(t, map[string]string{
				"Gotenberg-Webhook-Url":        "http://127.0.0.1/webhook",
				"Gotenberg-Webhook-Events-Url": "http://127.0.0.1/events",
				"Gotenberg-Webhook-Method":     "GET",
			})
			defer cancel()

			err = webhookMiddleware(w).Handler(func(*echo.Context) error { return nil })(c)

			want := http.StatusBadRequest
			if tc.refused {
				want = http.StatusForbidden
			}
			if status, message := api.ParseError(err); status != want {
				t.Fatalf("status = %d (%s), want %d", status, message, want)
			}
		})
	}
}

func TestWebhook_Provision_UnusableEnvironmentProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "://%zz")

	_, err := provisionWebhook(t)
	if err != nil {
		t.Fatalf("expected no error without the environment proxy, got: %v", err)
	}

	_, err = provisionWebhook(t, "--webhook-enable-environment-proxy")
	if err == nil || !strings.Contains(err.Error(), "--webhook-enable-environment-proxy") || !strings.Contains(err.Error(), "HTTPS_PROXY") {
		t.Fatalf("expected an error naming the flag and HTTPS_PROXY, got: %v", err)
	}
}
