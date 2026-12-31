package chromium

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// chromiumHomeDirName is the directory, in Chromium's user profile directory,
// that Gotenberg makes Chromium's HOME.
const chromiumHomeDirName = "gotenberg-home"

// nssCertificatesFilename is the file of an NSS database that holds the
// certificates and their trust, and nssKeysFilename the one that holds its
// password. A database opens without the second, and has no password then.
const (
	nssCertificatesFilename = "cert9.db"
	nssKeysFilename         = "key4.db"
)

// nssBuildDirPath is where certutil works: a filesystem in memory. certutil
// waits for the disk a dozen times per run, which takes seconds on a slow or
// busy one.
const nssBuildDirPath = "/dev/shm"

// nssDatabase holds the files of an NSS database by name, a few hundred
// kilobytes for a hundred certificates. Every Chromium gets a copy: see
// [prepareChromiumHome].
type nssDatabase map[string][]byte

// buildNSSDatabase makes an NSS database of the certificates of the managed
// policies, on top of those of the NSS database in the home directory. It also
// returns what an operator has to know: the certificates it left out.
//
// certutil works in memory, or in the temporary directory where a container has
// no room for it there.
func buildNSSDatabase(ctx context.Context, certutilBinPath string, certificates []policyCertificate) (nssDatabase, []string, error) {
	database, warnings, err := fillNSSDatabase(ctx, certutilBinPath, nssBuildDirPath, certificates)
	if err == nil || ctx.Err() != nil {
		return database, warnings, err
	}

	return fillNSSDatabase(ctx, certutilBinPath, os.TempDir(), certificates)
}

// fillNSSDatabase is [buildNSSDatabase] in a new directory of parentDirPath,
// which it removes.
func fillNSSDatabase(ctx context.Context, certutilBinPath, parentDirPath string, certificates []policyCertificate) (nssDatabase, []string, error) {
	dirPath, err := os.MkdirTemp(parentDirPath, "gotenberg-nssdb-")
	if err != nil {
		return nil, nil, fmt.Errorf("create NSS database directory: %w", err)
	}
	defer os.RemoveAll(dirPath)

	var warnings []string
	database := "sql:" + dirPath

	homeWarning, err := createNSSDatabase(ctx, certutilBinPath, dirPath)
	if err != nil {
		return nil, nil, err
	}
	if homeWarning != "" {
		warnings = append(warnings, homeWarning)
	}

	for i, certificate := range certificates {
		// certutil reads the certificate from its standard input.
		output, err := runCertutil(ctx, certutilBinPath, certificate.der, "-A", "-d", database, "-n", fmt.Sprintf("gotenberg-policy-%d", i+1), "-t", certificate.trust)
		if err == nil {
			continue
		}

		// certutil exits with the same status whatever happens. It prints
		// this when the certificate itself is at fault, and not the database.
		if !strings.Contains(output, "could not decode certificate") {
			return nil, nil, fmt.Errorf("add %s to the NSS database: %w", certificate.name, err)
		}

		effect := "Chromium does not trust it"
		if certificate.trust == nssTrustDistrusted {
			effect = "Chromium does NOT distrust it"
		}
		warnings = append(warnings, fmt.Sprintf("%s, in Chromium's managed policies at CHROMIUM_MANAGED_POLICIES_DIR_PATH, is left out and %s, as certutil refuses it; fix or remove it: %s", certificate.name, effect, output))
	}

	files := make(nssDatabase)
	for _, filename := range []string{nssCertificatesFilename, nssKeysFilename} {
		files[filename], err = os.ReadFile(filepath.Join(dirPath, filename))
		if err != nil {
			return nil, nil, fmt.Errorf("read NSS database: %w", err)
		}
	}

	return files, warnings, nil
}

// createNSSDatabase creates an NSS database in dirPath. It starts from the
// certificates of the one in the home directory, where Chromium looks for the
// certificates of its user, or empty without one. It returns a warning when it
// cannot read that one.
func createNSSDatabase(ctx context.Context, certutilBinPath, dirPath string) (string, error) {
	path := filepath.Join(dirPath, nssCertificatesFilename)
	homePath := filepath.Join(os.Getenv("HOME"), ".pki", "nssdb", nssCertificatesFilename)

	create := func() error {
		_, err := runCertutil(ctx, certutilBinPath, nil, "-N", "-d", "sql:"+dirPath, "--empty-password")
		if err != nil {
			return fmt.Errorf("create NSS database: %w", err)
		}

		return nil
	}

	// Without its keys file: certutil would ask for its password.
	content, homeErr := os.ReadFile(homePath) //nolint:gosec
	if homeErr == nil {
		err := os.WriteFile(path, content, 0o600) //nolint:gosec
		if err != nil {
			return "", fmt.Errorf("copy the NSS database of the home directory: %w", err)
		}

		homeErr = create()
		if homeErr == nil {
			return "", nil
		}

		err = os.Remove(path)
		if err != nil {
			return "", fmt.Errorf("remove the copy of the NSS database of the home directory: %w", err)
		}
	}

	err := create()
	if err != nil {
		return "", err
	}

	if errors.Is(homeErr, os.ErrNotExist) {
		return "", nil
	}

	return fmt.Sprintf("Chromium goes without the certificates of the NSS database at %q, which Gotenberg cannot read; list them in a policy file at CHROMIUM_MANAGED_POLICIES_DIR_PATH instead: %s", homePath, homeErr), nil
}

// runCertutil runs certutil with stdin as its standard input. It returns what
// certutil printed, which its error holds too.
func runCertutil(ctx context.Context, binPath string, stdin []byte, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, binPath, args...) //nolint:gosec
	cmd.Stdin = bytes.NewReader(stdin)

	combined, err := cmd.CombinedOutput()
	output := string(bytes.TrimSpace(combined))
	if ctx.Err() != nil {
		return output, fmt.Errorf("run certutil: %w", ctx.Err())
	}
	if err != nil {
		return output, fmt.Errorf("run certutil: %w: %s", err, output)
	}

	return output, nil
}

// prepareChromiumHome creates homeDirPath, the HOME of a Chromium, with a copy
// of database in .pki/nssdb, where Chromium looks for it before anywhere else.
// Chromium's headless shell reads no policy file, and learns from nowhere else
// which certificates to trust or distrust.
//
// Chromium opens the database for writing, and goes without one if it cannot.
// Every Chromium gets its own, in its user profile directory, which stays
// writable under a read-only root filesystem and for an arbitrary user ID.
//
// The rest of the home directory, such as its fonts, is linked.
func prepareChromiumHome(homeDirPath string, database nssDatabase) error {
	databaseDirPath := filepath.Join(homeDirPath, ".pki", "nssdb")

	err := os.MkdirAll(databaseDirPath, 0o700)
	if err != nil {
		return fmt.Errorf("create NSS database directory: %w", err)
	}

	for filename, content := range database {
		err = os.WriteFile(filepath.Join(databaseDirPath, filename), content, 0o600)
		if err != nil {
			return fmt.Errorf("write NSS database: %w", err)
		}
	}

	userHomeDirPath := os.Getenv("HOME")
	if !filepath.IsAbs(userHomeDirPath) {
		return nil
	}

	entries, err := os.ReadDir(userHomeDirPath)
	if err != nil {
		// An arbitrary user ID may have no home directory, or one it cannot
		// read: Chromium would find nothing there either.
		return nil //nolint:nilerr
	}

	for _, entry := range entries {
		if entry.Name() == ".pki" {
			continue
		}

		err = os.Symlink(filepath.Join(userHomeDirPath, entry.Name()), filepath.Join(homeDirPath, entry.Name()))
		if err != nil {
			return fmt.Errorf("link the content of the home directory: %w", err)
		}
	}

	return nil
}

// chromiumHomeEnvironment returns the environment variables that make
// homeDirPath the home directory of Chromium. The caches stay where they were:
// Fontconfig would index the fonts again at every start.
func chromiumHomeEnvironment(homeDirPath string) []string {
	environment := []string{"HOME=" + homeDirPath}

	userHomeDirPath := os.Getenv("HOME")
	if os.Getenv("XDG_CACHE_HOME") == "" && userHomeDirPath != "" {
		environment = append(environment, "XDG_CACHE_HOME="+filepath.Join(userHomeDirPath, ".cache"))
	}

	return environment
}
