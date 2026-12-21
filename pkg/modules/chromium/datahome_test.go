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

// writeNSSDatabase writes files standing for an NSS database nobody may write
// to, as the one of the image under a read-only root filesystem.
func writeNSSDatabase(t *testing.T) string {
	t.Helper()

	dirPath := t.TempDir()
	for _, name := range []string{"cert9.db", "key4.db", "pkcs11.txt"} {
		err := os.WriteFile(filepath.Join(dirPath, name), []byte(name), 0o400)
		if err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	return dirPath
}

// Chromium opens its NSS database for writing, and goes without one if it
// cannot: the copy must be writable, whatever the database of the image is.
func TestPrepareChromiumDataHome_copiesTheNSSDatabase(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	nssDatabaseDirPath := writeNSSDatabase(t)
	err := os.Mkdir(filepath.Join(nssDatabaseDirPath, "directory"), 0o700)
	if err != nil {
		t.Fatalf("create directory: %v", err)
	}

	dataHomeDirPath := filepath.Join(t.TempDir(), chromiumDataHomeDirName)
	err = prepareChromiumDataHome(dataHomeDirPath, nssDatabaseDirPath)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	copyDirPath := filepath.Join(dataHomeDirPath, "pki", "nssdb")
	entries, err := os.ReadDir(copyDirPath)
	if err != nil {
		t.Fatalf("read the copy: %v", err)
	}
	if len(entries) != 3 {
		t.Fatalf("expected the 3 files of the database, got %d entries", len(entries))
	}

	for _, name := range []string{"cert9.db", "key4.db", "pkcs11.txt"} {
		path := filepath.Join(copyDirPath, name)

		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read the copy of %s: %v", name, err)
		}
		if string(content) != name {
			t.Errorf("expected the copy of %s to hold %q, got %q", name, name, content)
		}

		info, err := os.Stat(path)
		if err != nil {
			t.Fatalf("stat the copy of %s: %v", name, err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Errorf("expected the copy of %s to be writable by its owner alone, got %v", name, info.Mode().Perm())
		}
	}

	_, err = os.Lstat(filepath.Join(dataHomeDirPath, "fonts"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("expected no fonts link without a fonts directory, got %v", err)
	}
}

func TestPrepareChromiumDataHome_failsWithoutTheNSSDatabase(t *testing.T) {
	dataHomeDirPath := filepath.Join(t.TempDir(), chromiumDataHomeDirName)

	err := prepareChromiumDataHome(dataHomeDirPath, filepath.Join(t.TempDir(), "missing"))
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected an os.ErrNotExist error, got %v", err)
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

			dataHomeDirPath := filepath.Join(t.TempDir(), chromiumDataHomeDirName)
			err = prepareChromiumDataHome(dataHomeDirPath, writeNSSDatabase(t))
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
// points it at a data home that holds a copy it may write to.
func TestChromiumBrowser_Start_handsChromiumItsNSSDatabase(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())

	seen := startFakeChromium(t, browserArguments{nssDatabaseDirPath: writeNSSDatabase(t)}, strings.Join([]string{
		`database="$XDG_DATA_HOME/pki/nssdb"`,
		`{ echo "$XDG_DATA_HOME"; cat "$database/cert9.db"; echo; test -w "$database/cert9.db" && echo writable; } > "$SEEN"`,
	}, "\n"))

	lines := strings.Split(strings.TrimSpace(seen), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 lines from the fake Chromium, got %q", seen)
	}
	if !filepath.IsAbs(lines[0]) || filepath.Base(lines[0]) != chromiumDataHomeDirName {
		t.Errorf("expected XDG_DATA_HOME to be the data home of a user profile directory, got %q", lines[0])
	}
	if lines[1] != "cert9.db" {
		t.Errorf("expected the copy of cert9.db in the data home, got %q", lines[1])
	}
	if lines[2] != "writable" {
		t.Errorf("expected a writable copy of cert9.db, got %q", lines[2])
	}
}

// Without an NSS database to hand over, Chromium keeps the environment of
// Gotenberg.
func TestChromiumBrowser_Start_keepsTheDataHomeWithoutNSSDatabase(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())

	dataHomeDirPath := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dataHomeDirPath)

	seen := startFakeChromium(t, browserArguments{}, `echo "$XDG_DATA_HOME" > "$SEEN"`)

	if got := strings.TrimSpace(seen); got != dataHomeDirPath {
		t.Fatalf("expected XDG_DATA_HOME to stay %q, got %q", dataHomeDirPath, got)
	}
}
