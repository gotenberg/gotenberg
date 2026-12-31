package chromium

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fakeCertutil writes a shell script standing for certutil, and returns its
// path. Its databases are text: -N creates one that holds "new", keeps one that
// exists and fails on one that holds "corrupt", and -A adds a line with the
// trust and the certificate.
// The script runs script first, which finds the directory of the database in
// $dir.
func fakeCertutil(t *testing.T, script string) string {
	t.Helper()

	binPath := filepath.Join(t.TempDir(), "certutil")
	content := strings.Join([]string{
		"#!/bin/sh",
		`dir="${3#sql:}"`,
		script,
		`case "$1" in`,
		`-N) echo keys > "$dir/key4.db"; test -e "$dir/cert9.db" || echo new > "$dir/cert9.db"; ! grep corrupt "$dir/cert9.db" ;;`,
		`-A) echo "$5 $7 $(cat)" >> "$dir/cert9.db" ;;`,
		"esac",
	}, "\n")

	err := os.WriteFile(binPath, []byte(content), 0o700)
	if err != nil {
		t.Fatalf("write fake certutil: %v", err)
	}

	return binPath
}

// writeHomeNSSDatabase makes a new home directory, with an NSS database that
// holds content, and returns the path of that database.
func writeHomeNSSDatabase(t *testing.T, content string) string {
	t.Helper()

	homeDirPath := t.TempDir()
	t.Setenv("HOME", homeDirPath)

	dirPath := filepath.Join(homeDirPath, ".pki", "nssdb")
	err := os.MkdirAll(dirPath, 0o700)
	if err != nil {
		t.Fatalf("create NSS database directory: %v", err)
	}

	path := filepath.Join(dirPath, nssCertificatesFilename)
	err = os.WriteFile(path, []byte(content), 0o600)
	if err != nil {
		t.Fatalf("write NSS database: %v", err)
	}

	return path
}

func TestBuildNSSDatabase(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		// home is the NSS database of the home directory, "" for none.
		home   string
		script string
		expect string
		// expectWarnings holds a part of each warning.
		expectWarnings []string
	}{
		{
			scenario: "the certificates of the policies",
			expect:   "new\ngotenberg-policy-1 p,p,p first\ngotenberg-policy-2 CP,, second\ngotenberg-policy-3 ,, third\n",
		},
		{
			scenario: "on top of the database of the home directory",
			home:     "home\n",
			expect:   "home\ngotenberg-policy-1 p,p,p first\ngotenberg-policy-2 CP,, second\ngotenberg-policy-3 ,, third\n",
		},
		{
			scenario:       "without a corrupt database of the home directory",
			home:           "corrupt\n",
			expect:         "new\ngotenberg-policy-1 p,p,p first\ngotenberg-policy-2 CP,, second\ngotenberg-policy-3 ,, third\n",
			expectWarnings: []string{"which Gotenberg cannot read"},
		},
		{
			scenario: "without the certificates certutil refuses",
			script:   `case "$5" in *-1|*-2) echo "certutil: could not decode certificate: bad" >&2; exit 255 ;; esac`,
			expect:   "new\ngotenberg-policy-3 ,, third\n",
			expectWarnings: []string{
				"certificate 1 of CADistrustedCertificates, in Chromium's managed policies at CHROMIUM_MANAGED_POLICIES_DIR_PATH, is left out and Chromium does NOT distrust it",
				"certificate 1 of CACertificates, in Chromium's managed policies at CHROMIUM_MANAGED_POLICIES_DIR_PATH, is left out and Chromium does not trust it",
			},
		},
		{
			scenario: "in the fallback directory without room in memory",
			script:   `case "$1 $dir" in "-A ` + nssBuildDirPath + `/"*) echo "certutil: could not add certificate to token or database" >&2; exit 255 ;; esac`,
			expect:   "new\ngotenberg-policy-1 p,p,p first\ngotenberg-policy-2 CP,, second\ngotenberg-policy-3 ,, third\n",
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())
			if tc.home != "" {
				writeHomeNSSDatabase(t, tc.home)
			}

			fallbackDirPath := t.TempDir()
			t.Setenv("TMPDIR", fallbackDirPath)

			database, warnings, err := buildNSSDatabase(context.Background(), fakeCertutil(t, tc.script), []policyCertificate{
				{name: "certificate 1 of CADistrustedCertificates", der: []byte("first"), trust: nssTrustDistrusted},
				{name: "certificate 1 of CACertificates", der: []byte("second"), trust: nssTrustTrusted},
				{der: []byte("third"), trust: nssTrustHint},
			})
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			expect := nssDatabase{nssCertificatesFilename: []byte(tc.expect), nssKeysFilename: []byte("keys\n")}
			if !reflect.DeepEqual(database, expect) {
				t.Errorf("expected the database %q, got %q", expect, database)
			}

			if len(warnings) != len(tc.expectWarnings) {
				t.Fatalf("expected %d warning(s), got %q", len(tc.expectWarnings), warnings)
			}
			for i, expect := range tc.expectWarnings {
				if !strings.Contains(warnings[i], expect) {
					t.Errorf("expected warning %d to contain %q, got %q", i+1, expect, warnings[i])
				}
			}

			for _, dirPath := range []string{nssBuildDirPath, fallbackDirPath} {
				left, err := filepath.Glob(filepath.Join(dirPath, "gotenberg-nssdb-*"))
				if err != nil {
					t.Fatalf("list %q: %v", dirPath, err)
				}
				if len(left) != 0 {
					t.Errorf("expected no database left in %q, got %q", dirPath, left)
				}
			}
		})
	}
}

// A database without a certificate would lose a distrust: only what certutil
// says of the certificate itself leaves it out.
func TestBuildNSSDatabase_failsWithCertutil(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		script   string
		expect   string
	}{
		{
			scenario: "creating the database",
			script:   `echo "bad database" >&2; exit 1`,
			expect:   "create NSS database: run certutil: exit status 1: bad database",
		},
		{
			scenario: "adding a certificate",
			script:   `case "$1" in -A) echo "certutil: could not add certificate to token or database" >&2; exit 255 ;; esac`,
			expect:   "add certificate 1 of CADistrustedCertificates to the NSS database: run certutil: exit status 255: certutil: could not add certificate to token or database",
		},
		{
			scenario: "killed",
			script:   `case "$1" in -A) kill -9 $$ ;; esac`,
			expect:   "add certificate 1 of CADistrustedCertificates to the NSS database: run certutil: signal: killed: ",
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("HOME", t.TempDir())

			database, _, err := buildNSSDatabase(context.Background(), fakeCertutil(t, tc.script), []policyCertificate{
				{name: "certificate 1 of CADistrustedCertificates", der: []byte("first"), trust: nssTrustDistrusted},
			})
			if err == nil || err.Error() != tc.expect {
				t.Errorf("expected the error %q, got %v", tc.expect, err)
			}
			if database != nil {
				t.Errorf("expected no database, got %q", database)
			}
		})
	}
}

// The caller tells its own deadline from a failure of certutil.
func TestBuildNSSDatabase_stopsWithItsContext(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	_, _, err := buildNSSDatabase(ctx, fakeCertutil(t, "exec sleep 30"), nil)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("expected a context.DeadlineExceeded error, got %v", err)
	}
}

// Chromium opens the database for writing, and finds the rest of the home
// directory, such as its fonts, where it was.
func TestPrepareChromiumHome(t *testing.T) {
	homePath := writeHomeNSSDatabase(t, "home")
	userHomeDirPath := os.Getenv("HOME")

	err := os.MkdirAll(filepath.Join(userHomeDirPath, ".fonts"), 0o700)
	if err != nil {
		t.Fatalf("create fonts directory: %v", err)
	}

	homeDirPath := filepath.Join(t.TempDir(), chromiumHomeDirName)

	err = prepareChromiumHome(homeDirPath, nssDatabase{nssCertificatesFilename: []byte("policies")})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	path := filepath.Join(homeDirPath, ".pki", "nssdb", nssCertificatesFilename)
	err = os.WriteFile(path, []byte("written by Chromium"), 0o600)
	if err != nil {
		t.Errorf("expected a writable database, got %v", err)
	}

	content, err := os.ReadFile(homePath)
	if err != nil {
		t.Fatalf("read the database of the home directory: %v", err)
	}
	if !bytes.Equal(content, []byte("home")) {
		t.Errorf("expected the database of the home directory to stay, got %q", content)
	}

	target, err := os.Readlink(filepath.Join(homeDirPath, ".fonts"))
	if err != nil {
		t.Fatalf("read fonts link: %v", err)
	}
	if target != filepath.Join(userHomeDirPath, ".fonts") {
		t.Errorf("expected the fonts link to target those of %q, got %q", userHomeDirPath, target)
	}
}

// An arbitrary user ID may have no home directory, or one it cannot read.
func TestPrepareChromiumHome_withoutHomeDirectory(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		home     string
	}{
		{scenario: "no HOME", home: ""},
		{scenario: "a relative HOME", home: "home"},
		{scenario: "a HOME that does not exist", home: filepath.Join(t.TempDir(), "missing")},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("HOME", tc.home)

			homeDirPath := filepath.Join(t.TempDir(), chromiumHomeDirName)

			err := prepareChromiumHome(homeDirPath, nssDatabase{nssCertificatesFilename: []byte("policies")})
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			_, err = os.Stat(filepath.Join(homeDirPath, ".pki", "nssdb", nssCertificatesFilename))
			if err != nil {
				t.Errorf("expected the database, got %v", err)
			}
		})
	}
}

func TestChromiumHomeEnvironment(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		home     string
		cache    string
		expect   []string
	}{
		{scenario: "a home directory", home: "/home/user", expect: []string{"HOME=/new", "XDG_CACHE_HOME=/home/user/.cache"}},
		{scenario: "a cache directory", home: "/home/user", cache: "/cache", expect: []string{"HOME=/new"}},
		{scenario: "no home directory", expect: []string{"HOME=/new"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("HOME", tc.home)
			t.Setenv("XDG_CACHE_HOME", tc.cache)

			if got := chromiumHomeEnvironment("/new"); !reflect.DeepEqual(got, tc.expect) {
				t.Errorf("expected %q, got %q", tc.expect, got)
			}
		})
	}
}

// startFakeChromium is [startFakeChromiumOf] a new browser.
func startFakeChromium(t *testing.T, arguments browserArguments, script string) string {
	t.Helper()

	return startFakeChromiumOf(t, newChromiumBrowser(arguments).(*chromiumBrowser), script)
}

// startFakeChromiumOf makes b start a shell script standing for Chromium, which
// never answers on its DevTools pipe, and returns what the script wrote to the
// file at $SEEN before the start timed out.
func startFakeChromiumOf(t *testing.T, b *chromiumBrowser, script string) string {
	t.Helper()

	seenPath := filepath.Join(t.TempDir(), "seen")
	t.Setenv("SEEN", seenPath)

	b.arguments.binPath = fakeChromiumBinary(t, script+"\nexec sleep 30")
	b.arguments.hyphenDataDirPath = t.TempDir()
	b.arguments.wsUrlReadTimeout = 2 * time.Second

	err := b.Start(context.Background(), slog.New(slog.DiscardHandler))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected a context.DeadlineExceeded error, got %v", err)
	}

	seen, err := os.ReadFile(seenPath)
	if err != nil {
		t.Fatalf("read what the fake Chromium saw: %v", err)
	}

	return string(seen)
}

// Every Chromium gets a copy of one database: it takes a certutil run per
// certificate, and Chromium restarts often. A policy file that changed makes
// another one.
func TestChromiumBrowser_Start_handsChromiumItsNSSDatabase(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	first := testCertificate(t, testKey(t), "first")
	second := testCertificate(t, testKey(t), "second")
	source := testPolicySource(t, 0, map[string]string{
		"policy.json": testPolicy(policyCADistrustedCertificates, first),
	})

	certutilBinPath := source.certutilBinPath
	source.certutilBinPath = "missing"

	b := newChromiumBrowser(browserArguments{policies: source}).(*chromiumBrowser)

	// start starts a Chromium, and returns its HOME and the number of
	// certificates in its database, which it then writes to.
	start := func() (string, int) {
		t.Helper()

		seen := startFakeChromiumOf(t, b, `{ echo "$HOME"; grep -c gotenberg-policy "$HOME/.pki/nssdb/cert9.db"; echo changed > "$HOME/.pki/nssdb/cert9.db"; } > "$SEEN"`)

		var homeDirPath string
		var certificates int
		_, err := fmt.Sscan(seen, &homeDirPath, &certificates)
		if err != nil {
			t.Fatalf("read what the fake Chromium saw, %q: %v", seen, err)
		}

		return homeDirPath, certificates
	}

	homeDirPath, certificates := start()
	if filepath.Base(homeDirPath) != chromiumHomeDirName || certificates != 1 {
		t.Errorf("expected a home directory in the user profile directory with 1 certificate, got %q with %d", homeDirPath, certificates)
	}

	otherHomeDirPath, certificates := start()
	if otherHomeDirPath == homeDirPath || certificates != 1 {
		t.Errorf("expected another home directory with 1 certificate, got %q with %d", otherHomeDirPath, certificates)
	}

	err := os.WriteFile(filepath.Join(source.dirPath, "policy.json"), []byte(testPolicy(policyCADistrustedCertificates, first, second)), 0o600)
	if err != nil {
		t.Fatalf("write policy file: %v", err)
	}

	_, certificates = start()
	if certificates != 1 {
		t.Errorf("expected the last database when certutil fails, got %d certificate(s)", certificates)
	}

	source.certutilBinPath = certutilBinPath

	_, certificates = start()
	if certificates != 2 {
		t.Errorf("expected 2 certificates once the policy file changed, got %d", certificates)
	}
}

// Without a certificate to hand over, Chromium keeps the environment of
// Gotenberg.
func TestChromiumBrowser_Start_keepsTheHomeWithoutPolicyCertificates(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		policies func(t *testing.T) *policySource
	}{
		{
			scenario: "no managed policies",
			policies: func(_ *testing.T) *policySource { return nil },
		},
		{
			scenario: "managed policies without a certificate",
			policies: func(t *testing.T) *policySource {
				t.Helper()

				return testPolicySource(t, 0, map[string]string{"policy.json": `{"URLBlocklist": ["example.com"]}`})
			},
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			t.Setenv("TMPDIR", t.TempDir())

			homeDirPath := t.TempDir()
			t.Setenv("HOME", homeDirPath)

			seen := startFakeChromium(t, browserArguments{policies: tc.policies(t)}, `echo "$HOME" > "$SEEN"`)

			if got := strings.TrimSpace(seen); got != homeDirPath {
				t.Fatalf("expected HOME to stay %q, got %q", homeDirPath, got)
			}
		})
	}
}
