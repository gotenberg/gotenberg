package chromium

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// chromiumDataHomeDirName is the directory, in Chromium's user profile
// directory, that Gotenberg makes Chromium's XDG_DATA_HOME.
const chromiumDataHomeDirName = "gotenberg-data-home"

// chromiumDataHomeDirPath returns the directory Chromium gets as its
// XDG_DATA_HOME, or "" when Gotenberg has no NSS database to hand it.
func chromiumDataHomeDirPath(arguments browserArguments, userProfileDirPath string) string {
	if arguments.nssDatabaseDirPath == "" {
		return ""
	}

	return filepath.Join(userProfileDirPath, chromiumDataHomeDirName)
}

// prepareChromiumDataHome creates dataHomeDirPath, the XDG_DATA_HOME of
// Chromium, with a copy of the NSS database at nssDatabaseDirPath in
// pki/nssdb, where Chromium looks for it. That database names the
// certificates Chromium must not trust: its headless shell reads no managed
// policy, and learns them from nowhere else.
//
// Chromium opens the database for writing, and goes without one if it
// cannot. The one of the image is not writable under a read-only root
// filesystem, or for an arbitrary user ID, hence the copy.
//
// A data home also holds the fonts of the user, so the fonts directory of the
// data home Gotenberg runs with is linked into the new one.
//
// Chromium prefers $HOME/.pki/nssdb when that directory exists: see
// [homeNSSDatabaseDirPath].
func prepareChromiumDataHome(dataHomeDirPath, nssDatabaseDirPath string) error {
	copyDirPath := filepath.Join(dataHomeDirPath, "pki", "nssdb")

	err := os.MkdirAll(copyDirPath, 0o700)
	if err != nil {
		return fmt.Errorf("create NSS database directory: %w", err)
	}

	entries, err := os.ReadDir(nssDatabaseDirPath)
	if err != nil {
		return fmt.Errorf("read NSS database directory: %w", err)
	}

	for _, entry := range entries {
		if !entry.Type().IsRegular() {
			continue
		}

		err = copyFile(filepath.Join(nssDatabaseDirPath, entry.Name()), filepath.Join(copyDirPath, entry.Name()))
		if err != nil {
			return fmt.Errorf("copy NSS database file %q: %w", entry.Name(), err)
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
// place of the one in its XDG_DATA_HOME, so the certificates that
// [prepareChromiumDataHome] hands it are no longer distrusted.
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

// copyFile copies the file at sourcePath to targetPath, which only the
// current user may read and write.
func copyFile(sourcePath, targetPath string) (err error) {
	source, err := os.Open(sourcePath)
	if err != nil {
		return fmt.Errorf("open source: %w", err)
	}
	defer func() {
		_ = source.Close()
	}()

	target, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("create target: %w", err)
	}
	defer func() {
		closeErr := target.Close()
		if err == nil && closeErr != nil {
			err = fmt.Errorf("close target: %w", closeErr)
		}
	}()

	_, err = io.Copy(target, source)
	if err != nil {
		return fmt.Errorf("copy: %w", err)
	}

	return nil
}
