package chromium

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// chromiumDataHomeDirName is the directory, in Chromium's user profile
// directory, that Gotenberg makes Chromium's XDG_DATA_HOME.
const chromiumDataHomeDirName = "gotenberg-data-home"

// prepareChromiumDataHome creates dataHomeDirPath, the XDG_DATA_HOME of
// Chromium, with an NSS database in pki/nssdb, where Chromium looks for it.
// certutil fills that database with the certificates of the managed
// policies: Chromium's headless shell reads no policy file, and learns from
// nowhere else which certificates to trust or distrust.
//
// Chromium opens the database for writing, and goes without one if it
// cannot. Every Chromium gets its own, in its user profile directory, which
// stays writable under a read-only root filesystem and for an arbitrary user
// ID.
//
// A data home also holds the fonts of the user, so the fonts directory of the
// data home Gotenberg runs with is linked into the new one.
//
// Chromium prefers $HOME/.pki/nssdb when that directory exists: see
// [homeNSSDatabaseDirPath].
func prepareChromiumDataHome(ctx context.Context, dataHomeDirPath, certutilBinPath string, certificates []policyCertificate) error {
	databaseDirPath := filepath.Join(dataHomeDirPath, "pki", "nssdb")

	err := os.MkdirAll(databaseDirPath, 0o700)
	if err != nil {
		return fmt.Errorf("create NSS database directory: %w", err)
	}

	database := "sql:" + databaseDirPath

	err = runCertutil(ctx, certutilBinPath, nil, "-N", "-d", database, "--empty-password")
	if err != nil {
		return fmt.Errorf("create NSS database: %w", err)
	}

	for i, certificate := range certificates {
		// certutil reads the certificate from its standard input.
		err = runCertutil(ctx, certutilBinPath, certificate.der, "-A", "-d", database, "-n", fmt.Sprintf("gotenberg-policy-%d", i+1), "-t", certificate.trust)
		if err != nil {
			return fmt.Errorf("add certificate %d of the managed policies to the NSS database: %w", i+1, err)
		}
	}

	fontsDirPath := filepath.Join(environmentDataHomeDirPath(), "fonts")
	if !filepath.IsAbs(fontsDirPath) {
		return nil
	}

	_, err = os.Stat(fontsDirPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("stat fonts directory of the data home: %w", err)
	}

	err = os.Symlink(fontsDirPath, filepath.Join(dataHomeDirPath, "fonts"))
	if err != nil {
		return fmt.Errorf("create symlink to the fonts directory of the data home: %w", err)
	}

	return nil
}

// runCertutil runs certutil with stdin as its standard input, and returns
// what it printed with its failure.
func runCertutil(ctx context.Context, binPath string, stdin []byte, args ...string) error {
	cmd := exec.CommandContext(ctx, binPath, args...) //nolint:gosec
	cmd.Stdin = bytes.NewReader(stdin)

	output, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("run certutil: %w: %s", err, bytes.TrimSpace(output))
	}

	return nil
}

// environmentDataHomeDirPath returns the XDG data home Gotenberg runs with:
// XDG_DATA_HOME, or .local/share in the home directory. It returns "" when
// neither is known.
func environmentDataHomeDirPath() string {
	dataHomeDirPath := os.Getenv("XDG_DATA_HOME")
	if dataHomeDirPath != "" {
		return dataHomeDirPath
	}

	homeDirPath := os.Getenv("HOME")
	if homeDirPath == "" {
		return ""
	}

	return filepath.Join(homeDirPath, ".local", "share")
}

// homeNSSDatabaseDirPath returns the NSS database directory of the home
// directory, or "" when it does not exist. Chromium reads that database in
// place of the one in its XDG_DATA_HOME, so the certificates of the managed
// policies do not reach it: see [prepareChromiumDataHome].
func homeNSSDatabaseDirPath() string {
	homeDirPath := os.Getenv("HOME")
	if homeDirPath == "" {
		return ""
	}

	dirPath := filepath.Join(homeDirPath, ".pki", "nssdb")

	info, err := os.Stat(dirPath) //nolint:gosec
	if err != nil || !info.IsDir() {
		return ""
	}

	return dirPath
}
