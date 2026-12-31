package chromium

import (
	"bytes"
	"context"
	"encoding/asn1"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// The managed policies of Chromium that Gotenberg applies in its place, since
// Chromium's headless shell reads no policy file. Each lists certificates,
// DER in Base64, which reach Chromium through its NSS database: see
// [buildNSSDatabase].
const (
	policyCACertificates           = "CACertificates"
	policyCAHintCertificates       = "CAHintCertificates"
	policyCADistrustedCertificates = "CADistrustedCertificates"
)

// The NSS trust flags that stand for a policy, as certutil takes them. The
// first field of each is the trust for TLS.
const (
	// nssTrustTrusted makes a certificate a trust anchor and a trusted server
	// certificate, as CACertificates does.
	nssTrustTrusted = "CP,,"
	// nssTrustHint gives no trust: Chromium may build a chain through the
	// certificate, as CAHintCertificates allows.
	nssTrustHint = ",,"
	// nssTrustDistrusted distrusts a certificate for every usage, as
	// CADistrustedCertificates does.
	nssTrustDistrusted = "p,p,p"
)

// policyFilesSettleInterval is how long the policy files stay untouched
// before Gotenberg reads them again, so that it reads no file half written.
// Chromium waits as long.
const policyFilesSettleInterval = 5 * time.Second

// policyCertificate is a certificate a managed policy lists, with the NSS
// trust flags that stand for that policy.
type policyCertificate struct {
	// name tells the policy and the position of the certificate in it.
	name  string
	der   []byte
	trust string
}

// managedPolicies is what Gotenberg makes of Chromium's managed policy files.
type managedPolicies struct {
	// certificates are the certificates of the policies Gotenberg applies.
	certificates []policyCertificate
	// skipped tells which files, policies and certificates Gotenberg could
	// not read. Chromium skips them too, without a word.
	skipped []string
	// ignored are the names of the other policies, sorted. Nothing applies
	// them.
	ignored []string
	// unreadable is the error of the last file Gotenberg could not read, which
	// may hold any policy. It counts as skipped too.
	unreadable error
	// refused holds a warning for each certificate certutil refuses, and for
	// the NSS database of the home directory when Gotenberg cannot read it.
	refused []string
}

// warnings returns what an operator has to know about the policies: what
// Gotenberg skipped, and what nothing applies.
func (policies managedPolicies) warnings() []string {
	var warnings []string

	if len(policies.skipped) != 0 {
		warnings = append(warnings, fmt.Sprintf("Chromium's managed policies at CHROMIUM_MANAGED_POLICIES_DIR_PATH are skipped in part, as Chromium does with what it cannot read: %s", strings.Join(policies.skipped, "; ")))
	}

	if len(policies.ignored) != 0 {
		warnings = append(warnings, fmt.Sprintf("Chromium's headless shell reads no managed policy, and Gotenberg applies %s, %s and %s alone: the files at CHROMIUM_MANAGED_POLICIES_DIR_PATH also set %s, which nothing applies", policyCACertificates, policyCAHintCertificates, policyCADistrustedCertificates, strings.Join(policies.ignored, ", ")))
	}

	return append(warnings, policies.refused...)
}

// readManagedPolicies reads the policy files of dirPath as Chromium does.
// Each file is a JSON object of policies, in the dialect [standardJSON]
// describes. When several files set a policy, the last file in lexicographic
// order wins. A file that does not parse, a policy that is not a list and a
// certificate that is not DER in Base64 are skipped, and the rest applies.
//
// Chromium distrusts the public key of each certificate of
// CADistrustedCertificates. So a certificate that another policy lists is
// distrusted too when it holds such a key.
func readManagedPolicies(dirPath string) (managedPolicies, error) {
	// Sorted by filename.
	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return managedPolicies{}, fmt.Errorf("read directory: %w", err)
	}

	var result managedPolicies
	policies := make(map[string]json.RawMessage)

	for _, entry := range entries {
		path := filepath.Join(dirPath, entry.Name())

		// Not the type of the entry: a mounted Kubernetes ConfigMap holds
		// symlinks to its files.
		info, err := os.Stat(path) //nolint:gosec
		if err != nil {
			result.unreadable = err
			result.skipped = append(result.skipped, fmt.Sprintf("file %q: %s", entry.Name(), err))
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}

		content, err := os.ReadFile(path) //nolint:gosec
		if err != nil {
			result.unreadable = err
			result.skipped = append(result.skipped, fmt.Sprintf("file %q: %s", entry.Name(), err))
			continue
		}

		file, err := parsePolicyFile(content)
		if err != nil {
			result.skipped = append(result.skipped, fmt.Sprintf("file %q: %s", entry.Name(), err))
			continue
		}

		maps.Copy(policies, file)
	}

	seen := make(map[string]struct{})
	distrustedKeys := make(map[string]struct{})

	// From the strongest policy to the weakest: a certificate that several
	// policies list ends up distrusted, as in Chromium. The distrusted ones
	// come first in the result too, as an NSS database keeps the first of two
	// certificates with the same issuer and serial number.
	for _, policy := range []struct {
		name  string
		trust string
	}{
		{name: policyCADistrustedCertificates, trust: nssTrustDistrusted},
		{name: policyCACertificates, trust: nssTrustTrusted},
		{name: policyCAHintCertificates, trust: nssTrustHint},
	} {
		value, ok := policies[policy.name]
		if !ok {
			continue
		}
		delete(policies, policy.name)

		var list []json.RawMessage
		err = json.Unmarshal(value, &list)
		if err != nil {
			result.skipped = append(result.skipped, fmt.Sprintf("policy %s: not a list", policy.name))
			continue
		}

		var invalid []string

		for i, item := range list {
			der, publicKey, err := parsePolicyCertificate(item)
			if err != nil {
				invalid = append(invalid, strconv.Itoa(i+1))
				continue
			}

			if policy.trust == nssTrustDistrusted {
				distrustedKeys[string(publicKey)] = struct{}{}
			}

			_, ok := seen[string(der)]
			if ok {
				continue
			}
			seen[string(der)] = struct{}{}

			trust := policy.trust
			_, ok = distrustedKeys[string(publicKey)]
			if ok {
				trust = nssTrustDistrusted
			}

			result.certificates = append(result.certificates, policyCertificate{name: fmt.Sprintf("certificate %d of %s", i+1, policy.name), der: der, trust: trust})
		}

		if len(invalid) != 0 {
			result.skipped = append(result.skipped, fmt.Sprintf("policy %s: not a DER certificate in Base64 at position %s", policy.name, strings.Join(invalid, ", ")))
		}
	}

	for name := range policies {
		result.ignored = append(result.ignored, name)
	}
	slices.Sort(result.ignored)

	return result, nil
}

// parsePolicyFile parses the content of a policy file: a JSON object of
// policies by name.
func parsePolicyFile(content []byte) (map[string]json.RawMessage, error) {
	standard, err := standardJSON(content)
	if err != nil {
		return nil, fmt.Errorf("not JSON: %w", err)
	}

	// Without the comments, which may be in any encoding.
	if !utf8.Valid(standard) {
		return nil, errors.New("not UTF-8")
	}

	var file map[string]json.RawMessage
	err = json.Unmarshal(standard, &file)
	if err != nil {
		return nil, fmt.Errorf("not a JSON object: %w", err)
	}
	if file == nil {
		return nil, errors.New("not a JSON object")
	}

	return file, nil
}

// parsePolicyCertificate parses an item of a certificate policy: a string,
// the DER of a certificate in Base64. It returns the certificate and its
// public key.
func parsePolicyCertificate(item json.RawMessage) ([]byte, []byte, error) {
	var encoded string
	err := json.Unmarshal(item, &encoded)
	if err != nil {
		return nil, nil, fmt.Errorf("parse as a string: %w", err)
	}

	// The decoder would skip them, and Chromium does not.
	if strings.ContainsAny(encoded, "\r\n") {
		return nil, nil, errors.New("decode from Base64: line break")
	}

	der, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return nil, nil, fmt.Errorf("decode from Base64: %w", err)
	}

	publicKey, err := certificatePublicKey(der)
	if err != nil {
		return nil, nil, fmt.Errorf("parse as a DER certificate: %w", err)
	}

	return der, publicKey, nil
}

// certificatePublicKey returns the SubjectPublicKeyInfo of a DER
// certificate, which is what Chromium distrusts of a certificate of
// CADistrustedCertificates. Like Chromium, it reads the certificate up to
// that field, and no further.
func certificatePublicKey(der []byte) ([]byte, error) {
	var certificate struct {
		TBSCertificate struct {
			Version      int `asn1:"optional,explicit,default:0,tag:0"`
			SerialNumber asn1.RawValue
			Signature    asn1.RawValue
			Issuer       asn1.RawValue
			Validity     asn1.RawValue
			Subject      asn1.RawValue
			PublicKey    asn1.RawValue
		}
	}

	rest, err := asn1.Unmarshal(der, &certificate)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, errors.New("data after the certificate")
	}

	publicKey := certificate.TBSCertificate.PublicKey
	if publicKey.Class != asn1.ClassUniversal || publicKey.Tag != asn1.TagSequence || !publicKey.IsCompound {
		return nil, errors.New("public key is not a sequence")
	}

	return publicKey.FullBytes, nil
}

// standardJSON rewrites the JSON dialect of Chromium's policy files as
// standard JSON. Chromium allows a byte order mark, comments, a comma after
// the last item of a list or of an object, line breaks in a string, and the
// \xNN escape.
func standardJSON(content []byte) ([]byte, error) {
	content = bytes.TrimPrefix(content, []byte("\xef\xbb\xbf"))
	standard := make([]byte, 0, len(content))

	// last is the last byte written that is no white space.
	var last byte

	for i := 0; i < len(content); {
		c := content[i]

		switch c {
		case '"':
			end, err := appendStandardString(&standard, content, i)
			if err != nil {
				return nil, err
			}

			i = end
			last = c
		case '/':
			end, err := skipComment(content, i)
			if err != nil {
				return nil, err
			}

			standard = append(standard, ' ')
			i = end
		case ',':
			next, err := skipWhiteSpaceAndComments(content, i+1)
			if err != nil {
				return nil, err
			}

			closes := next < len(content) && (content[next] == ']' || content[next] == '}')
			follows := last != 0 && last != '[' && last != '{' && last != ',' && last != ':'
			if closes && follows {
				// A comma after the last item.
				i++
				continue
			}

			standard = append(standard, c)
			i++
			last = c
		case ' ', '\t', '\n', '\r':
			standard = append(standard, c)
			i++
		default:
			standard = append(standard, c)
			i++
			last = c
		}
	}

	return standard, nil
}

// appendStandardString appends the string that starts at content[start], a
// double quote, as a standard JSON string. It returns the index after the
// string.
func appendStandardString(standard *[]byte, content []byte, start int) (int, error) {
	*standard = append(*standard, '"')

	for i := start + 1; i < len(content); {
		c := content[i]

		switch {
		case c == '"':
			*standard = append(*standard, c)
			return i + 1, nil
		case c == '\\':
			if i+1 >= len(content) {
				return 0, errors.New("string without an end")
			}

			if content[i+1] != 'x' {
				*standard = append(*standard, c, content[i+1])
				i += 2
				continue
			}

			if i+3 >= len(content) || !isHexDigit(content[i+2]) || !isHexDigit(content[i+3]) {
				return 0, errors.New(`\x escape without two hexadecimal digits`)
			}

			// The two digits are a code point, not a byte.
			*standard = append(*standard, `\u00`...)
			*standard = append(*standard, content[i+2], content[i+3])
			i += 4
		case c == '\n' || c == '\r':
			*standard = fmt.Appendf(*standard, `\u%04x`, c)
			i++
		default:
			*standard = append(*standard, c)
			i++
		}
	}

	return 0, errors.New("string without an end")
}

// skipComment returns the index after the comment that starts at
// content[start], a slash.
func skipComment(content []byte, start int) (int, error) {
	rest := content[start:]

	switch {
	case bytes.HasPrefix(rest, []byte("//")):
		end := bytes.IndexAny(rest, "\r\n")
		if end == -1 {
			return len(content), nil
		}

		return start + end + 1, nil
	case bytes.HasPrefix(rest, []byte("/*")):
		// Chromium takes "/*/" for a whole comment.
		end := bytes.Index(rest[1:], []byte("*/"))
		if end == -1 {
			return 0, errors.New("comment without an end")
		}

		return start + 1 + end + 2, nil
	default:
		return 0, errors.New("slash that starts no comment")
	}
}

// skipWhiteSpaceAndComments returns the index of the first byte, from
// content[start], that is neither white space nor part of a comment.
func skipWhiteSpaceAndComments(content []byte, start int) (int, error) {
	for i := start; i < len(content); {
		switch content[i] {
		case ' ', '\t', '\n', '\r':
			i++
		case '/':
			end, err := skipComment(content, i)
			if err != nil {
				return 0, err
			}

			i = end
		default:
			return i, nil
		}
	}

	return len(content), nil
}

// isHexDigit reports whether c is a hexadecimal digit.
func isHexDigit(c byte) bool {
	return ('0' <= c && c <= '9') || ('a' <= c && c <= 'f') || ('A' <= c && c <= 'F')
}

// policyFilesStamp identifies the state of the policy files of dirPath by
// their names, sizes and modification times, which is how Chromium tells a
// change. It also returns the latest modification, of the directory or of a
// file.
func policyFilesStamp(dirPath string) (string, time.Time, error) {
	dir, err := os.Stat(dirPath) //nolint:gosec
	if err != nil {
		return "", time.Time{}, fmt.Errorf("stat directory: %w", err)
	}

	entries, err := os.ReadDir(dirPath)
	if err != nil {
		return "", time.Time{}, fmt.Errorf("read directory: %w", err)
	}

	var stamp strings.Builder
	modifiedAt := dir.ModTime()

	for _, entry := range entries {
		info, err := os.Stat(filepath.Join(dirPath, entry.Name())) //nolint:gosec
		if err != nil {
			fmt.Fprintf(&stamp, "%q unreadable\n", entry.Name())
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}

		fmt.Fprintf(&stamp, "%q %d %d\n", entry.Name(), info.Size(), info.ModTime().UnixNano())

		if info.ModTime().After(modifiedAt) {
			modifiedAt = info.ModTime()
		}
	}

	return stamp.String(), modifiedAt, nil
}

// policySource hands out Chromium's managed policies. A policy file that
// changes applies to the next Chromium that starts: the headless shell reads
// its NSS database once.
//
// It is not safe for concurrent use.
type policySource struct {
	dirPath         string
	certutilBinPath string
	// settle is [policyFilesSettleInterval], but in tests.
	settle time.Duration

	// policies are the policies of the last read, database their certificates,
	// nil without any, and stamp the state of the files at that time.
	policies managedPolicies
	database nssDatabase
	stamp    string
}

// newPolicySource reads the policy files of dirPath for the first time. It
// fails when it cannot read the directory, or make a database of the
// certificates.
func newPolicySource(ctx context.Context, dirPath, certutilBinPath string) (*policySource, error) {
	source := &policySource{
		dirPath:         dirPath,
		certutilBinPath: certutilBinPath,
		settle:          policyFilesSettleInterval,
	}

	stamp, _, err := policyFilesStamp(dirPath)
	if err != nil {
		return nil, err
	}

	policies, err := readManagedPolicies(dirPath)
	if err != nil {
		return nil, err
	}

	if policies.unreadable != nil {
		// Read again at the next start, whether the files look the same or not.
		stamp = ""
	}

	err = source.set(ctx, policies, stamp)
	if err != nil {
		return nil, err
	}

	return source, nil
}

// set makes the database of the certificates of policies, and replaces the
// policies of the last read once it is complete.
func (source *policySource) set(ctx context.Context, policies managedPolicies, stamp string) error {
	var database nssDatabase

	if len(policies.certificates) != 0 {
		var err error
		database, policies.refused, err = buildNSSDatabase(ctx, source.certutilBinPath, policies.certificates)
		if err != nil {
			return err
		}
	}

	source.policies = policies
	source.database = database
	source.stamp = stamp

	return nil
}

// refresh reads the policy files again if they changed since the last read and
// have settled, and reports whether the policies are new. Files that have not
// settled wait for the next start. On an error, such as a file that cannot be
// read, the policies of the last read stay: the certificates they distrust stay
// distrusted.
func (source *policySource) refresh(ctx context.Context) (bool, error) {
	// Before the read: a file that changes during it has a new stamp next
	// time.
	stamp, modifiedAt, err := policyFilesStamp(source.dirPath)
	if err != nil {
		return false, err
	}

	if stamp == source.stamp {
		return false, nil
	}

	// A modification time ahead of the clock never settles, so it does not
	// count.
	age := time.Since(modifiedAt)
	if age >= 0 && age < source.settle {
		return false, nil
	}

	policies, err := readManagedPolicies(source.dirPath)
	if err != nil {
		return false, err
	}
	if policies.unreadable != nil {
		return false, policies.unreadable
	}

	err = source.set(ctx, policies, stamp)
	if err != nil {
		return false, err
	}

	return true, nil
}
