package api

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestApi_Validate_Auth(t *testing.T) {
	base := func() *Api {
		return &Api{port: 3000, timeout: 30 * time.Second, rootPath: "/", correlationIdHeader: "Gotenberg-Trace", archiveCfg: archiveConfig{maxEntries: 10000, maxRatio: 100}}
	}

	for _, tc := range []struct {
		scenario string
		mutate   func(*Api)
		wantErr  string // substring expected in the error, "" means no error
	}{
		{"no auth", func(*Api) {}, ""},
		{"no time limit", func(a *Api) { a.timeout = 0 }, "invalid value '0s' for --api-timeout (API_TIMEOUT): give a duration above 0"},
		{"basic auth only", func(a *Api) { a.basicAuthUsername = "foo" }, ""},
		{
			"oidc auth valid",
			func(a *Api) {
				a.oidcEnabled = true
				a.oidcIssuer = "https://tenant.example.com/"
				a.oidcAudience = "gotenberg"
			},
			"",
		},
		{
			"basic and oidc are mutually exclusive",
			func(a *Api) {
				a.basicAuthUsername = "foo"
				a.oidcEnabled = true
				a.oidcIssuer = "https://tenant.example.com/"
				a.oidcAudience = "gotenberg"
			},
			"cannot both be enabled",
		},
		{
			"oidc missing issuer",
			func(a *Api) { a.oidcEnabled = true; a.oidcAudience = "gotenberg" },
			"issuer must not be empty",
		},
		{
			"oidc missing audience",
			func(a *Api) { a.oidcEnabled = true; a.oidcIssuer = "https://tenant.example.com/" },
			"audience must not be empty",
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			a := base()
			tc.mutate(a)

			err := a.Validate()

			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("expected no error, got %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("error = %v, want a substring %q", err, tc.wantErr)
			}
		})
	}
}

func TestApi_warnInsecureDebugRoute(t *testing.T) {
	for _, tc := range []struct {
		scenario     string
		api          *Api
		expectWarn   bool
		expectFields []string
	}{
		{
			scenario:     "debug route on with no auth warns",
			api:          &Api{enableDebugRoute: true},
			expectWarn:   true,
			expectFields: []string{"--api-enable-debug-route", "API_ENABLE_DEBUG_ROUTE", "--api-enable-basic-auth", "API_ENABLE_BASIC_AUTH", "--api-enable-oidc-auth", "API_ENABLE_OIDC_AUTH"},
		},
		{
			scenario:   "debug route off is silent",
			api:        &Api{enableDebugRoute: false},
			expectWarn: false,
		},
		{
			scenario:   "basic auth silences it",
			api:        &Api{enableDebugRoute: true, basicAuthUsername: "foo"},
			expectWarn: false,
		},
		{
			scenario:   "oidc silences it",
			api:        &Api{enableDebugRoute: true, oidcEnabled: true},
			expectWarn: false,
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			buf := new(bytes.Buffer)
			tc.api.logger = slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelWarn}))

			tc.api.warnInsecureDebugRoute()

			logged := buf.String()
			if !tc.expectWarn {
				if logged != "" {
					t.Fatalf("expected no warning, got: %s", logged)
				}
				return
			}

			if logged == "" {
				t.Fatal("expected a warning, got none")
			}
			// Every flag named must carry its environment variable.
			for _, want := range tc.expectFields {
				if !strings.Contains(logged, want) {
					t.Fatalf("warning does not mention %q: %s", want, logged)
				}
			}
			if strings.Contains(logged, "—") {
				t.Fatalf("warning must not contain an em dash: %s", logged)
			}
		})
	}
}

// The warning reads a.logger, which is nil until Provision assigns it.
func TestApi_warnInsecureDebugRoute_NilLoggerDoesNotPanic(t *testing.T) {
	api := Api{enableDebugRoute: true}
	api.warnInsecureDebugRoute()
}

func TestSpanServerName(t *testing.T) {
	for _, tc := range []struct {
		bindIp string
		want   string
	}{
		{"", ""},
		{"0.0.0.0", ""},
		{"::", ""},
		{"127.0.0.1", "127.0.0.1:3000"},
		{"::1", "[::1]:3000"},
	} {
		t.Run(tc.bindIp, func(t *testing.T) {
			if got := spanServerName(tc.bindIp, 3000); got != tc.want {
				t.Errorf("spanServerName(%q, 3000) = %q, want %q", tc.bindIp, got, tc.want)
			}
		})
	}
}
