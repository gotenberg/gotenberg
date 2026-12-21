package chromium

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// testKey returns a new key for the certificates of a test.
func testKey(t *testing.T) *ecdsa.PrivateKey {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}

	return key
}

// testCertificate returns the DER of a self-signed certificate named
// commonName, which holds the public key of key.
func testCertificate(t *testing.T, key *ecdsa.PrivateKey, commonName string) []byte {
	t.Helper()

	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: commonName},
		NotBefore:             time.Unix(0, 0),
		NotAfter:              time.Unix(0, 0).Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create certificate: %v", err)
	}

	return der
}

// testPolicy returns a policy file that sets the policy name to a list of
// certificates.
func testPolicy(name string, certificates ...[]byte) string {
	items := make([]string, len(certificates))
	for i, certificate := range certificates {
		items[i] = `"` + base64.StdEncoding.EncodeToString(certificate) + `"`
	}

	return `{"` + name + `": [` + strings.Join(items, ", ") + `]}`
}

// writePolicyFiles writes files, by name, to a new directory, and returns its
// path.
func writePolicyFiles(t *testing.T, files map[string]string) string {
	t.Helper()

	dirPath := t.TempDir()
	for name, content := range files {
		err := os.WriteFile(filepath.Join(dirPath, name), []byte(content), 0o600)
		if err != nil {
			t.Fatalf("write policy file: %v", err)
		}
	}

	return dirPath
}

// testPolicySource returns the policy source of a new directory that holds
// files, with settle as its settle interval. It looks at the files every
// time.
func testPolicySource(t *testing.T, settle time.Duration, files map[string]string) *policySource {
	t.Helper()

	source, err := newPolicySource(writePolicyFiles(t, files))
	if err != nil {
		t.Fatalf("create policy source: %v", err)
	}
	source.settle = settle
	source.checkInterval = 0

	return source
}

func TestReadManagedPolicies(t *testing.T) {
	firstKey := testKey(t)
	first := testCertificate(t, firstKey, "first")
	// Holds the key of first, as a cross-certificate does.
	firstCross := testCertificate(t, firstKey, "first cross")
	second := testCertificate(t, testKey(t), "second")
	third := testCertificate(t, testKey(t), "third")

	encoded := func(certificate []byte) string {
		return base64.StdEncoding.EncodeToString(certificate)
	}

	for _, tc := range []struct {
		scenario string
		files    map[string]string
		expect   []policyCertificate
		// expectSkipped holds the start of each skipped entry.
		expectSkipped []string
		expectIgnored []string
	}{
		{
			scenario: "no file",
		},
		{
			scenario: "a distrusted certificate",
			files:    map[string]string{"policy.json": testPolicy(policyCADistrustedCertificates, first)},
			expect:   []policyCertificate{{der: first, trust: nssTrustDistrusted}},
		},
		{
			scenario: "the three policies, across files",
			files: map[string]string{
				"a.json": testPolicy(policyCADistrustedCertificates, third),
				"b.json": testPolicy(policyCACertificates, second),
				"c.json": testPolicy(policyCAHintCertificates, first),
			},
			expect: []policyCertificate{
				{der: first, trust: nssTrustHint},
				{der: second, trust: nssTrustTrusted},
				{der: third, trust: nssTrustDistrusted},
			},
		},
		{
			scenario: "the last file wins a policy",
			files: map[string]string{
				"a.json": testPolicy(policyCADistrustedCertificates, first),
				"b.json": testPolicy(policyCADistrustedCertificates, second),
			},
			expect: []policyCertificate{{der: second, trust: nssTrustDistrusted}},
		},
		{
			scenario: "a certificate of a hint and of a trust policy is trusted",
			files: map[string]string{
				"a.json": testPolicy(policyCAHintCertificates, first),
				"b.json": testPolicy(policyCACertificates, first),
			},
			expect: []policyCertificate{{der: first, trust: nssTrustTrusted}},
		},
		{
			scenario: "a certificate of every policy is distrusted",
			files: map[string]string{
				"a.json": testPolicy(policyCAHintCertificates, first),
				"b.json": testPolicy(policyCACertificates, first),
				"c.json": testPolicy(policyCADistrustedCertificates, first),
			},
			expect: []policyCertificate{{der: first, trust: nssTrustDistrusted}},
		},
		{
			scenario: "a trusted certificate that holds a distrusted key is distrusted",
			files: map[string]string{
				"a.json": testPolicy(policyCACertificates, firstCross, second),
				"b.json": testPolicy(policyCADistrustedCertificates, first),
			},
			expect: []policyCertificate{
				{der: firstCross, trust: nssTrustDistrusted},
				{der: second, trust: nssTrustTrusted},
				{der: first, trust: nssTrustDistrusted},
			},
		},
		{
			scenario: "the other policies are ignored",
			files: map[string]string{
				"policy.json": `{"URLBlocklist": ["example.com"], "CADistrustedCertificates": ["` + encoded(first) + `"], "CACertificatesWithConstraints": []}`,
			},
			expect:        []policyCertificate{{der: first, trust: nssTrustDistrusted}},
			expectIgnored: []string{"CACertificatesWithConstraints", "URLBlocklist"},
		},
		{
			scenario: "the JSON dialect of Chromium",
			files: map[string]string{
				"policy.json": "\xef\xbb\xbf// Distrusted.\n{\n  \"CADistrustedCertificates\": [\n    \"" + encoded(first) + "\", /* first */\n  ],\n}\n",
			},
			expect: []policyCertificate{{der: first, trust: nssTrustDistrusted}},
		},
		{
			scenario: "a file that does not parse is skipped, the others apply",
			files: map[string]string{
				"a.json": `{"CADistrustedCertificates": [`,
				"b.json": `["CADistrustedCertificates"]`,
				"c.json": `null`,
				"d.json": "{\"CACertificates\": []}\xff",
				"e.json": testPolicy(policyCADistrustedCertificates, first),
			},
			expect: []policyCertificate{{der: first, trust: nssTrustDistrusted}},
			expectSkipped: []string{
				`file "a.json": not a JSON object`,
				`file "b.json": not a JSON object`,
				`file "c.json": not a JSON object`,
				`file "d.json": not UTF-8`,
			},
		},
		{
			scenario: "a policy that is no list is skipped, the others apply",
			files: map[string]string{
				"policy.json": `{"CADistrustedCertificates": "` + encoded(first) + `", "CACertificates": ["` + encoded(second) + `"]}`,
			},
			expect:        []policyCertificate{{der: second, trust: nssTrustTrusted}},
			expectSkipped: []string{"policy CADistrustedCertificates: not a list"},
		},
		{
			scenario: "what is no certificate is skipped, the others apply",
			files: map[string]string{
				"policy.json": `{"CADistrustedCertificates": ["` + encoded(first) + `", 5, "not Base64", "` + encoded([]byte("not DER")) + `", "` + encoded(second)[:8] + `\n` + encoded(second)[8:] + `", null, "` + encoded(third) + `"]}`,
			},
			expect: []policyCertificate{
				{der: first, trust: nssTrustDistrusted},
				{der: third, trust: nssTrustDistrusted},
			},
			expectSkipped: []string{"policy CADistrustedCertificates: not a DER certificate in Base64 at position 2, 3, 4, 5, 6"},
		},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			policies, err := readManagedPolicies(writePolicyFiles(t, tc.files))
			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			if !reflect.DeepEqual(policies.certificates, tc.expect) {
				t.Errorf("expected %d certificate(s) %v, got %d: %v", len(tc.expect), trusts(tc.expect), len(policies.certificates), trusts(policies.certificates))
			}

			if len(policies.skipped) != len(tc.expectSkipped) {
				t.Fatalf("expected %d skipped %q, got %q", len(tc.expectSkipped), tc.expectSkipped, policies.skipped)
			}
			for i, expect := range tc.expectSkipped {
				if !strings.HasPrefix(policies.skipped[i], expect) {
					t.Errorf("expected skipped entry %d to start with %q, got %q", i+1, expect, policies.skipped[i])
				}
			}

			if !reflect.DeepEqual(policies.ignored, tc.expectIgnored) {
				t.Errorf("expected the ignored policies %q, got %q", tc.expectIgnored, policies.ignored)
			}

			expectWarnings := 0
			if len(tc.expectSkipped) != 0 {
				expectWarnings++
			}
			if len(tc.expectIgnored) != 0 {
				expectWarnings++
			}
			if got := len(policies.warnings()); got != expectWarnings {
				t.Errorf("expected %d warning(s), got %d: %q", expectWarnings, got, policies.warnings())
			}
		})
	}
}

// trusts returns the trust flags of certificates, for the message of a
// failed test.
func trusts(certificates []policyCertificate) []string {
	flags := make([]string, len(certificates))
	for i, certificate := range certificates {
		flags[i] = certificate.trust
	}

	return flags
}

// A mounted Kubernetes ConfigMap holds a symlink per file, to a directory
// that is itself a symlink.
func TestReadManagedPolicies_readsSymlinksAndSkipsDirectories(t *testing.T) {
	first := testCertificate(t, testKey(t), "first")

	dirPath := t.TempDir()
	dataDirPath := filepath.Join(dirPath, "..data")

	err := os.Mkdir(dataDirPath, 0o700)
	if err != nil {
		t.Fatalf("create directory: %v", err)
	}

	err = os.WriteFile(filepath.Join(dataDirPath, "policy.json"), []byte(testPolicy(policyCADistrustedCertificates, first)), 0o600)
	if err != nil {
		t.Fatalf("write policy file: %v", err)
	}

	err = os.Symlink(filepath.Join("..data", "policy.json"), filepath.Join(dirPath, "policy.json"))
	if err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	err = os.Symlink(filepath.Join("..data", "gone.json"), filepath.Join(dirPath, "gone.json"))
	if err != nil {
		t.Fatalf("create symlink: %v", err)
	}

	policies, err := readManagedPolicies(dirPath)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	expect := []policyCertificate{{der: first, trust: nssTrustDistrusted}}
	if !reflect.DeepEqual(policies.certificates, expect) {
		t.Errorf("expected the certificate behind the symlink, got %d certificate(s)", len(policies.certificates))
	}

	if len(policies.skipped) != 1 || !strings.HasPrefix(policies.skipped[0], `file "gone.json": `) {
		t.Errorf("expected the symlink to no file to be skipped, got %q", policies.skipped)
	}
}

func TestReadManagedPolicies_failsWithoutDirectory(t *testing.T) {
	_, err := readManagedPolicies(filepath.Join(t.TempDir(), "none"))
	if err == nil || !strings.HasPrefix(err.Error(), "read directory: ") {
		t.Fatalf("expected a read directory error, got %v", err)
	}
}

// The policy file of the Gotenberg image distrusts three roots.
func TestReadManagedPolicies_readsThePolicyFileOfTheImage(t *testing.T) {
	policies, err := readManagedPolicies(filepath.Join("..", "..", "..", "build", "chromium-policies"))
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	if len(policies.certificates) != 3 {
		t.Fatalf("expected 3 certificates, got %d", len(policies.certificates))
	}

	for i, certificate := range policies.certificates {
		if certificate.trust != nssTrustDistrusted {
			t.Errorf("expected certificate %d to be distrusted, got the trust %q", i+1, certificate.trust)
		}

		parsed, err := x509.ParseCertificate(certificate.der)
		if err != nil {
			t.Errorf("parse certificate %d: %v", i+1, err)
			continue
		}

		publicKey, err := certificatePublicKey(certificate.der)
		if err != nil {
			t.Errorf("read the public key of certificate %d: %v", i+1, err)
			continue
		}
		if string(publicKey) != string(parsed.RawSubjectPublicKeyInfo) {
			t.Errorf("expected the public key of certificate %d, %q", i+1, parsed.Subject.CommonName)
		}
	}

	if len(policies.warnings()) != 0 {
		t.Errorf("expected no warning, got %q", policies.warnings())
	}
}

func TestCertificatePublicKey(t *testing.T) {
	key := testKey(t)
	first := testCertificate(t, key, "first")
	cross := testCertificate(t, key, "cross")
	other := testCertificate(t, testKey(t), "other")

	publicKey, err := certificatePublicKey(first)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}

	parsed, err := x509.ParseCertificate(first)
	if err != nil {
		t.Fatalf("parse certificate: %v", err)
	}
	if string(publicKey) != string(parsed.RawSubjectPublicKeyInfo) {
		t.Errorf("expected the SubjectPublicKeyInfo of the certificate")
	}

	crossPublicKey, err := certificatePublicKey(cross)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if string(crossPublicKey) != string(publicKey) {
		t.Errorf("expected two certificates of one key to have one public key")
	}

	otherPublicKey, err := certificatePublicKey(other)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if string(otherPublicKey) == string(publicKey) {
		t.Errorf("expected two keys to differ")
	}

	for _, tc := range []struct {
		scenario string
		der      []byte
	}{
		{scenario: "nothing", der: nil},
		{scenario: "not DER", der: []byte("not DER")},
		{scenario: "a part of a certificate", der: first[:len(first)/3]},
		{scenario: "more than a certificate", der: append(append([]byte{}, first...), 0x00)},
		{scenario: "a sequence that is no certificate", der: []byte{0x30, 0x03, 0x02, 0x01, 0x01}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			_, err := certificatePublicKey(tc.der)
			if err == nil {
				t.Fatal("expected an error, got none")
			}
		})
	}
}

func TestStandardJSON(t *testing.T) {
	for _, tc := range []struct {
		scenario string
		content  string
		// expect is standard JSON of the same value, "" when content is
		// not JSON, even to Chromium.
		expect string
	}{
		{
			scenario: "standard JSON",
			content:  `{"a": [1, "b", {"c": null}], "d": "e/f"}`,
			expect:   `{"a": [1, "b", {"c": null}], "d": "e/f"}`,
		},
		{
			scenario: "a byte order mark",
			content:  "\xef\xbb\xbf{\"a\": 1}",
			expect:   `{"a": 1}`,
		},
		{
			scenario: "comments",
			content:  "// one\n{/* two */\"a\"/* three */:// four\r1, \"b\": 2 /* five */} // six",
			expect:   `{"a": 1, "b": 2}`,
		},
		{
			scenario: "what looks like a comment in a string",
			content:  `{"a": "// b", "c": "/* d */", "e": "f\"// g"}`,
			expect:   `{"a": "// b", "c": "/* d */", "e": "f\"// g"}`,
		},
		{
			scenario: "a comma after the last item",
			content:  "{\"a\": [1, 2,], \"b\": {\"c\": 3, // four\n}, \"d\": [[],],}",
			expect:   `{"a": [1, 2], "b": {"c": 3}, "d": [[]]}`,
		},
		{
			scenario: "what looks like a comma after the last item in a string",
			content:  `{"a": ",]", "b": ",}"}`,
			expect:   `{"a": ",]", "b": ",}"}`,
		},
		{
			scenario: "control characters in a string",
			content:  "{\"a\": \"b\tc\nd\x00e\"}",
			expect:   `{"a": "b\tc\nd\u0000e"}`,
		},
		{
			scenario: "the escapes of Chromium",
			content:  `{"a": "b\vc\x41\xe9\\x41\\"}`,
			expect:   `{"a": "b\u000bcA\u00e9\\x41\\"}`,
		},
		{scenario: "a comma alone in a list", content: `[,]`},
		{scenario: "a comma alone in an object", content: `{,}`},
		{scenario: "two commas", content: `[1,,]`},
		{scenario: "a comma after a colon", content: `{"a":,}`},
		{scenario: "a comma at the start", content: `,]`},
		{scenario: "a comment without an end", content: `{"a": 1} /* b`},
		{scenario: "a string without an end", content: `{"a": "b`},
		{scenario: "a backslash without an end", content: `{"a": "b\`},
		{scenario: "an \\x escape of one digit", content: `{"a": "\x4"}`},
		{scenario: "an \\x escape of no digit", content: `{"a": "\xzz"}`},
		{scenario: "a slash", content: `{"a": 1}/`},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			standard, err := standardJSON([]byte(tc.content))

			if tc.expect == "" {
				if err == nil && json.Valid(standard) {
					t.Fatalf("expected no JSON, got %q", standard)
				}

				return
			}

			if err != nil {
				t.Fatalf("expected no error, got %v", err)
			}

			var got, expect any

			err = json.Unmarshal(standard, &got)
			if err != nil {
				t.Fatalf("expected standard JSON, got %q: %v", standard, err)
			}

			err = json.Unmarshal([]byte(tc.expect), &expect)
			if err != nil {
				t.Fatalf("parse the expected JSON: %v", err)
			}

			if !reflect.DeepEqual(got, expect) {
				t.Errorf("expected the value of %s, got %s", tc.expect, standard)
			}
		})
	}
}

func TestPolicyFilesStamp(t *testing.T) {
	dirPath := writePolicyFiles(t, map[string]string{"a.json": "{}"})
	path := filepath.Join(dirPath, "a.json")

	stamp := func() string {
		t.Helper()

		stamp, _, err := policyFilesStamp(dirPath)
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}

		return stamp
	}

	initial := stamp()
	if got := stamp(); got != initial {
		t.Fatalf("expected one stamp for one state, got %q then %q", initial, got)
	}

	err := os.Mkdir(filepath.Join(dirPath, "directory"), 0o700)
	if err != nil {
		t.Fatalf("create directory: %v", err)
	}
	if got := stamp(); got != initial {
		t.Errorf("expected a directory to leave the stamp alone, got %q then %q", initial, got)
	}

	err = os.WriteFile(path, []byte(`{"a": 1}`), 0o600)
	if err != nil {
		t.Fatalf("write policy file: %v", err)
	}
	resized := stamp()
	if resized == initial {
		t.Errorf("expected another stamp for another size")
	}

	modifiedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	err = os.Chtimes(path, modifiedAt, modifiedAt)
	if err != nil {
		t.Fatalf("set modification time: %v", err)
	}
	touched := stamp()
	if touched == resized {
		t.Errorf("expected another stamp for another modification time")
	}

	err = os.WriteFile(filepath.Join(dirPath, "b.json"), []byte("{}"), 0o600)
	if err != nil {
		t.Fatalf("write policy file: %v", err)
	}
	added := stamp()
	if added == touched {
		t.Errorf("expected another stamp for another file")
	}

	err = os.Remove(path)
	if err != nil {
		t.Fatalf("remove policy file: %v", err)
	}
	if got := stamp(); got == added {
		t.Errorf("expected another stamp without the file")
	}

	_, latest, err := policyFilesStamp(dirPath)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if time.Since(latest) > time.Minute {
		t.Errorf("expected the latest modification to be the one of the directory, got %v", latest)
	}

	_, _, err = policyFilesStamp(filepath.Join(dirPath, "none"))
	if err == nil {
		t.Fatal("expected an error without a directory, got none")
	}
}

func TestPolicySource(t *testing.T) {
	first := testCertificate(t, testKey(t), "first")
	second := testCertificate(t, testKey(t), "second")

	one := testPolicy(policyCADistrustedCertificates, first)
	two := testPolicy(policyCADistrustedCertificates, first, second)

	// write replaces the policy file of source, modified at modifiedAt like
	// its directory.
	write := func(t *testing.T, source *policySource, content string, modifiedAt time.Time) {
		t.Helper()

		path := filepath.Join(source.dirPath, "policy.json")

		err := os.WriteFile(path, []byte(content), 0o600)
		if err != nil {
			t.Fatalf("write policy file: %v", err)
		}

		// Chromium counts the modification of the directory too.
		for _, modified := range []string{path, source.dirPath} {
			err = os.Chtimes(modified, modifiedAt, modifiedAt)
			if err != nil {
				t.Fatalf("set modification time: %v", err)
			}
		}
	}

	// refresh returns the number of certificates after a refresh, and
	// whether they are new.
	refresh := func(t *testing.T, source *policySource) (int, bool) {
		t.Helper()

		policies, changed, err := source.refresh()
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}

		return len(policies.certificates), changed
	}

	t.Run("no directory", func(t *testing.T) {
		_, err := newPolicySource(filepath.Join(t.TempDir(), "none"))
		if err == nil {
			t.Fatal("expected an error, got none")
		}
	})

	t.Run("files that stay", func(t *testing.T) {
		source := testPolicySource(t, 0, map[string]string{"policy.json": one})

		if got := len(source.current().certificates); got != 1 {
			t.Fatalf("expected 1 certificate, got %d", got)
		}
		if source.stale() {
			t.Error("expected files that stay not to be stale")
		}
		if count, changed := refresh(t, source); count != 1 || changed {
			t.Errorf("expected the 1 certificate of the first read, got %d, new: %t", count, changed)
		}
	})

	t.Run("files that changed", func(t *testing.T) {
		source := testPolicySource(t, time.Minute, map[string]string{"policy.json": one})

		write(t, source, two, time.Now().Add(-time.Hour))

		if !source.stale() {
			t.Fatal("expected changed files to be stale")
		}
		if count, changed := refresh(t, source); count != 2 || !changed {
			t.Fatalf("expected 2 new certificates, got %d, new: %t", count, changed)
		}
		if got := len(source.current().certificates); got != 2 {
			t.Errorf("expected 2 certificates, got %d", got)
		}
		if source.stale() {
			t.Error("expected files that were read not to be stale")
		}
		if count, changed := refresh(t, source); count != 2 || changed {
			t.Errorf("expected the 2 certificates of the last read, got %d, new: %t", count, changed)
		}
	})

	t.Run("files that just changed wait", func(t *testing.T) {
		source := testPolicySource(t, time.Hour, map[string]string{"policy.json": one})

		write(t, source, two, time.Now())

		if source.stale() {
			t.Error("expected files that just changed not to be stale yet")
		}
		if count, changed := refresh(t, source); count != 1 || changed {
			t.Errorf("expected the 1 certificate of the first read, got %d, new: %t", count, changed)
		}

		write(t, source, two, time.Now().Add(-2*time.Hour))

		if !source.stale() {
			t.Error("expected files left alone for the settle interval to be stale")
		}
	})

	t.Run("a modification time ahead of the clock", func(t *testing.T) {
		source := testPolicySource(t, 50*time.Millisecond, map[string]string{"policy.json": one})

		write(t, source, two, time.Now().Add(time.Hour))

		if source.stale() {
			t.Error("expected files that just changed not to be stale yet")
		}

		time.Sleep(100 * time.Millisecond)

		if !source.stale() {
			t.Fatal("expected the files to be stale once the settle interval passed")
		}
		if count, changed := refresh(t, source); count != 2 || !changed {
			t.Errorf("expected 2 new certificates, got %d, new: %t", count, changed)
		}
	})

	t.Run("one look per check interval", func(t *testing.T) {
		source := testPolicySource(t, 0, map[string]string{"policy.json": one})
		source.checkInterval = time.Hour

		if source.stale() {
			t.Fatal("expected files that stay not to be stale")
		}

		write(t, source, two, time.Now().Add(-time.Hour))

		if source.stale() {
			t.Error("expected no second look at the files within the check interval")
		}

		// A start reads the files, whatever the last look found.
		if count, changed := refresh(t, source); count != 2 || !changed {
			t.Fatalf("expected 2 new certificates, got %d, new: %t", count, changed)
		}

		write(t, source, one, time.Now().Add(-2*time.Hour))

		if !source.stale() {
			t.Fatal("expected a look at the files after a start")
		}

		write(t, source, two, time.Now().Add(-3*time.Hour))
		_, _, err := source.refresh()
		if err != nil {
			t.Fatalf("expected no error, got %v", err)
		}

		if source.stale() {
			t.Error("expected files that were read not to be stale")
		}
	})

	t.Run("a directory that went away", func(t *testing.T) {
		source := testPolicySource(t, 0, map[string]string{"policy.json": one})

		err := os.RemoveAll(source.dirPath)
		if err != nil {
			t.Fatalf("remove directory: %v", err)
		}

		if source.stale() {
			t.Error("expected an unreadable directory not to be stale")
		}

		policies, changed, err := source.refresh()
		if err == nil {
			t.Error("expected an error, got none")
		}
		if len(policies.certificates) != 1 || changed {
			t.Errorf("expected the 1 certificate of the first read, got %d, new: %t", len(policies.certificates), changed)
		}
	})
}
