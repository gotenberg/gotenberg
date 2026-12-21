package chromium

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeCertutil writes a shell script standing for certutil, and returns its
// path with the path of the file it appends each call to: its arguments on
// one line, its standard input on the next. The script then runs script.
func fakeCertutil(t *testing.T, script string) (string, string) {
	t.Helper()

	dirPath := t.TempDir()
	binPath := filepath.Join(dirPath, "certutil")
	callsPath := filepath.Join(dirPath, "calls")

	content := "#!/bin/sh\n{ echo \"$*\"; cat; echo; } >> '" + callsPath + "'\n" + script + "\n"
	err := os.WriteFile(binPath, []byte(content), 0o700)
	if err != nil {
		t.Fatalf("write fake certutil: %v", err)
	}

	return binPath, callsPath
}

// Chromium's headless shell reads no policy file: the certificates of the
// managed policies reach it through an NSS database, with the trust that
// stands for their policy.
func TestPrepareChromiumDataHome_fillsTheNSSDatabase(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	certutilBinPath, callsPath := fakeCertutil(t, "")
	dataHomeDirPath := filepath.Join(t.TempDir(), chromiumDataHomeDirName)

	err := prepareChromiumDataHome(context.Background(), dataHomeDirPath, certutilBinPath, []policyCertificate{
		{der: []byte("first"), trust: nssTrustDistrusted},
		{der: []byte("second"), trust: nssTrustTrusted},
		{der: []byte("third"), trust: nssTrustHint},
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	databaseDirPath := filepath.Join(dataHomeDirPath, "pki", "nssdb")
	info, err := os.Stat(databaseDirPath)
	if err != nil {
		t.Fatalf("stat the NSS database directory: %v", err)
	}
	if info.Mode().Perm() != 0o700 {
		t.Errorf("expected an NSS database directory for its owner alone, got %v", info.Mode().Perm())
	}

	calls, err := os.ReadFile(callsPath)
	if err != nil {
		t.Fatalf("read the calls of the fake certutil: %v", err)
	}

	expect := strings.Join([]string{
		"-N -d sql:" + databaseDirPath + " --empty-password",
		"",
		"-A -d sql:" + databaseDirPath + " -n gotenberg-policy-1 -t p,p,p",
		"first",
		"-A -d sql:" + databaseDirPath + " -n gotenberg-policy-2 -t CP,,",
		"second",
		"-A -d sql:" + databaseDirPath + " -n gotenberg-policy-3 -t ,,",
		"third",
		"",
	}, "\n")
	if string(calls) != expect {
		t.Errorf("expected the certutil calls:\n%s\ngot:\n%s", expect, calls)
	}

	_, err = os.Lstat(filepath.Join(dataHomeDirPath, "fonts"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected no fonts link without a fonts directory, got %v", err)
	}
}

func TestPrepareChromiumDataHome_failsWithCertutil(t *testing.T) {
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
			script:   `case "$1" in -A) echo "bad certificate" >&2; exit 1 ;; esac`,
			expect:   "add certificate 1 of the managed policies to the NSS database: run certutil: exit status 1: bad certificate",
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			certutilBinPath, _ := fakeCertutil(t, tc.script)
			dataHomeDirPath := filepath.Join(t.TempDir(), chromiumDataHomeDirName)

			err := prepareChromiumDataHome(context.Background(), dataHomeDirPath, certutilBinPath, []policyCertificate{
				{der: []byte("first"), trust: nssTrustDistrusted},
			})
			if err == nil || err.Error() != tc.expect {
				t.Fatalf("expected the error %q, got %v", tc.expect, err)
			}
		})
	}
}

// Fontconfig reads the fonts of the user from the data home: Chromium must
// still find them in the one Gotenberg gives it.
func TestPrepareChromiumDataHome_linksTheFontsOfTheDataHome(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		// environment sets the variables and returns the data home they name.
		environment func(t *testing.T) string
	}{
		{
			scenario: "XDG_DATA_HOME",
			environment: func(t *testing.T) string {
				t.Helper()

				dirPath := t.TempDir()
				t.Setenv("XDG_DATA_HOME", dirPath)
				t.Setenv("HOME", t.TempDir())

				return dirPath
			},
		},
		{
			scenario: "home directory",
			environment: func(t *testing.T) string {
				t.Helper()

				homeDirPath := t.TempDir()
				t.Setenv("XDG_DATA_HOME", "")
				t.Setenv("HOME", homeDirPath)

				return filepath.Join(homeDirPath, ".local", "share")
			},
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			fontsDirPath := filepath.Join(tc.environment(t), "fonts")
			err := os.MkdirAll(fontsDirPath, 0o700)
			if err != nil {
				t.Fatalf("create fonts directory: %v", err)
			}

			certutilBinPath, _ := fakeCertutil(t, "")
			dataHomeDirPath := filepath.Join(t.TempDir(), chromiumDataHomeDirName)

			err = prepareChromiumDataHome(context.Background(), dataHomeDirPath, certutilBinPath, nil)
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			target, err := os.Readlink(filepath.Join(dataHomeDirPath, "fonts"))
			if err != nil {
				t.Fatalf("read fonts link: %v", err)
			}
			if target != fontsDirPath {
				t.Errorf("expected the fonts link to target %q, got %q", fontsDirPath, target)
			}
		})
	}
}

func TestHomeNSSDatabaseDirPath(t *testing.T) {
	homeDirPath := t.TempDir()
	t.Setenv("HOME", homeDirPath)

	if got := homeNSSDatabaseDirPath(); got != "" {
		t.Fatalf("expected no NSS database in an empty home directory, got %q", got)
	}

	dirPath := filepath.Join(homeDirPath, ".pki", "nssdb")
	err := os.MkdirAll(dirPath, 0o700)
	if err != nil {
		t.Fatalf("create NSS database directory: %v", err)
	}

	if got := homeNSSDatabaseDirPath(); got != dirPath {
		t.Fatalf("expected %q, got %q", dirPath, got)
	}

	t.Setenv("HOME", "")
	if got := homeNSSDatabaseDirPath(); got != "" {
		t.Fatalf("expected no NSS database without a home directory, got %q", got)
	}
}

// startFakeChromium starts a shell script standing for Chromium, which never
// answers on its DevTools pipe, and returns what the script wrote to the file
// at $SEEN before the start timed out.
func startFakeChromium(t *testing.T, arguments browserArguments, script string) string {
	t.Helper()

	seenPath := filepath.Join(t.TempDir(), "seen")
	t.Setenv("SEEN", seenPath)

	arguments.binPath = fakeChromiumBinary(t, script+"\nexec sleep 30")
	arguments.hyphenDataDirPath = t.TempDir()
	arguments.wsUrlReadTimeout = 500 * time.Millisecond

	b := newChromiumBrowser(arguments).(*chromiumBrowser)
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

// Chromium looks for its NSS database in its XDG_DATA_HOME: every start
// points it at a data home of its own, which holds the database certutil
// filled.
func TestChromiumBrowser_Start_handsChromiumItsNSSDatabase(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	// Stands for the database file certutil creates.
	certutilBinPath, _ := fakeCertutil(t, `case "$1" in -N) echo created > "${3#sql:}/cert9.db" ;; esac`)

	seen := startFakeChromium(t, browserArguments{
		certutilBinPath: certutilBinPath,
		policies: testPolicySource(t, 0, map[string]string{
			"policy.json": testPolicy(policyCADistrustedCertificates, testCertificate(t, testKey(t), "first")),
		}),
	}, strings.Join([]string{
		`database="$XDG_DATA_HOME/pki/nssdb"`,
		`{ echo "$XDG_DATA_HOME"; cat "$database/cert9.db"; test -w "$database/cert9.db" && echo writable; } > "$SEEN"`,
	}, "\n"))

	lines := strings.Split(strings.TrimSpace(seen), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines from the fake Chromium, got %q", seen)
	}
	if !filepath.IsAbs(lines[0]) || filepath.Base(lines[0]) != chromiumDataHomeDirName {
		t.Errorf("expected XDG_DATA_HOME to be the data home of a user profile directory, got %q", lines[0])
	}
	if lines[1] != "created" {
		t.Errorf("expected the database certutil created in the data home, got %q", lines[1])
	}
	if lines[2] != "writable" {
		t.Errorf("expected a writable database, got %q", lines[2])
	}
}

// Chromium follows its policy files as they change: every start reads them
// again, and hands Chromium the certificates they list by then.
func TestChromiumBrowser_Start_readsThePoliciesAgain(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	first := testCertificate(t, testKey(t), "first")
	second := testCertificate(t, testKey(t), "second")

	certutilBinPath, callsPath := fakeCertutil(t, "")
	source := testPolicySource(t, 0, map[string]string{
		"policy.json": testPolicy(policyCADistrustedCertificates, first),
	})

	// added returns the number of certificates certutil added so far.
	added := func() int {
		t.Helper()

		calls, err := os.ReadFile(callsPath)
		if err != nil {
			t.Fatalf("read the calls of the fake certutil: %v", err)
		}

		return strings.Count(string(calls), "-A -d sql:")
	}

	arguments := browserArguments{certutilBinPath: certutilBinPath, policies: source}

	startFakeChromium(t, arguments, `echo started > "$SEEN"`)
	if got := added(); got != 1 {
		t.Fatalf("expected 1 certificate for the first Chromium, got %d", got)
	}

	err := os.WriteFile(filepath.Join(source.dirPath, "policy.json"), []byte(testPolicy(policyCADistrustedCertificates, first, second)), 0o600)
	if err != nil {
		t.Fatalf("write policy file: %v", err)
	}

	startFakeChromium(t, arguments, `echo started > "$SEEN"`)
	if got := added(); got != 3 {
		t.Fatalf("expected 2 more certificates for the second Chromium, 3 in all, got %d", got)
	}
}

// A certutil that fails leaves Chromium without the certificates of the
// managed policies: the start fails instead.
func TestChromiumBrowser_Start_failsWithCertutil(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	certutilBinPath, _ := fakeCertutil(t, `echo "bad database" >&2; exit 1`)

	b := newChromiumBrowser(browserArguments{
		binPath:           fakeChromiumBinary(t, "exec sleep 30"),
		hyphenDataDirPath: t.TempDir(),
		wsUrlReadTimeout:  500 * time.Millisecond,
		certutilBinPath:   certutilBinPath,
		policies: testPolicySource(t, 0, map[string]string{
			"policy.json": testPolicy(policyCADistrustedCertificates, testCertificate(t, testKey(t), "first")),
		}),
	}).(*chromiumBrowser)

	err := b.Start(context.Background(), slog.New(slog.DiscardHandler))
	if err == nil || !strings.Contains(err.Error(), "prepare Chromium's data home: create NSS database") {
		t.Fatalf("expected the start to fail on the NSS database, got %v", err)
	}
}

// Without a certificate to hand over, Chromium keeps the environment of
// Gotenberg.
func TestChromiumBrowser_Start_keepsTheDataHomeWithoutPolicyCertificates(t *testing.T) {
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

			dataHomeDirPath := t.TempDir()
			t.Setenv("XDG_DATA_HOME", dataHomeDirPath)

			seen := startFakeChromium(t, browserArguments{policies: tc.policies(t)}, `echo "$XDG_DATA_HOME" > "$SEEN"`)

			if got := strings.TrimSpace(seen); got != dataHomeDirPath {
				t.Fatalf("expected XDG_DATA_HOME to stay %q, got %q", dataHomeDirPath, got)
			}
		})
	}
}

// Chromium's headless shell reads the certificates of the managed policies
// once: a Chromium that runs is stale when the policy files change.
func TestChromiumBrowser_Stale(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	first := testCertificate(t, testKey(t), "first")

	without := newChromiumBrowser(browserArguments{}).(*chromiumBrowser)
	without.isStarted.Store(true)
	if without.Stale(logger) {
		t.Error("expected a Chromium without managed policies not to be stale")
	}

	source := testPolicySource(t, 0, map[string]string{"policy.json": testPolicy(policyCADistrustedCertificates, first)})
	b := newChromiumBrowser(browserArguments{policies: source}).(*chromiumBrowser)
	b.isStarted.Store(true)

	if b.Stale(logger) {
		t.Error("expected a Chromium not to be stale while its policy files stay")
	}

	err := os.WriteFile(filepath.Join(source.dirPath, "other.json"), []byte("{}"), 0o600)
	if err != nil {
		t.Fatalf("write policy file: %v", err)
	}

	if !b.Stale(logger) {
		t.Error("expected a Chromium to be stale once its policy files changed")
	}

	b.isStarted.Store(false)
	if b.Stale(logger) {
		t.Error("expected a Chromium that does not run not to be stale")
	}
}
