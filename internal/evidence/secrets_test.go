package evidence

import (
	"bytes"
	"strings"
	"testing"
)

func TestSecretPathDenylist(t *testing.T) {
	blocked := []string{
		".env",
		".ENV",
		"sub/.env",
		"sub/.ENV.local",
		".env.production",
		"Server.PEM",
		"certs/tls.key",
		"keystore.p12",
		"cert.PFX",
		"truststore.jks",
		"vault.kdbx",
		"id_rsa",
		"keys/ID_RSA.pub",
		"id_ed25519",
		"ssh/id_ed25519.pub",
		"id_ecdsa",
		"id_ecdsa.bak",
		"id_dsa",
		"id_dsa.old",
		".npmrc",
		"nested/.PYPIRC",
		".netrc",
		"k8s/kubeconfig",
		"KUBECONFIG",
		"secrets.yaml",
		"deploy/SECRETS.YML",
		"config/secrets.json",
		"gcp/credentials.json",
		"infra/terraform.tfstate",
		"infra/prod.TFSTATE.backup",
		".aws/credentials",
		"sub/.aws/credentials",
		"sub\\.AWS\\CREDENTIALS",
		".kube/config",
		"home/.kube/config",
		".docker/config.json",
		"ci/.docker/config.json",
		".git",
		".git/config",
		"sub/.GIT/HEAD",
		"./.env",
	}

	for _, p := range blocked {
		matched, rule := IsSecretPath(p)
		if !matched {
			t.Errorf("IsSecretPath(%q) = false, want true", p)
		}
		if rule == "" {
			t.Errorf("IsSecretPath(%q) returned empty rule name", p)
		}
	}

	allowed := []string{
		"secret_scanner.go",
		"internal/auth/credentials_provider.go",
		"internal/evidence/secrets.go",
		"docs/secrets_policy.md",
		"pkg/env/loader.go",
		"my_secrets.yaml",
		"pem_parser.go",
		"key_manager.go",
		"aws/credentials_helper.go",
		"kube/config_test.go",
		"docker/config.json",
		".gitignore",
		".github/workflows/ci.yml",
	}

	for _, p := range allowed {
		matched, rule := IsSecretPath(p)
		if matched {
			t.Errorf("IsSecretPath(%q) = true (rule=%q), want false", p, rule)
		}
	}
}

func TestSecretIsBinary(t *testing.T) {
	if IsBinary([]byte("hello world\nplain utf-8 text\n")) {
		t.Fatal("expected plain text not to be binary")
	}
	if IsBinary(nil) {
		t.Fatal("expected empty slice not to be binary")
	}
	if !IsBinary([]byte("abc\x00def")) {
		t.Fatal("expected NUL byte within first 8 KiB to be binary")
	}

	// NUL byte after 8 KiB should not trigger IsBinary.
	large := make([]byte, 8192+16)
	for i := range large {
		large[i] = 'a'
	}
	large[8192+5] = 0
	if IsBinary(large) {
		t.Fatal("expected NUL byte after 8 KiB not to trigger IsBinary")
	}
}

func TestSecretRedactPreservesLineCount(t *testing.T) {
	input := strings.Join([]string{
		"line 1: normal code",
		"-----BEGIN RSA PRIVATE KEY-----",
		"MIIEpAIBAAKCAQEA1234567890abcdef",
		"second line of key material",
		"-----END RSA PRIVATE KEY-----",
		"line 6: aws = AKIAIOSFODNN7EXAMPLE",
		"line 7: gh1 = ghp_1234567890abcdef1234567890abcdef1234",
		"line 8: gh2 = github_pat_11ABCDEFG_0123456789abcdef0123456789",
		"line 9: Authorization: Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.payload.sig",
		"line 10: openai = sk-proj-abcdefghijklmnopqrstuvwxyz123456",
		"line 11: trailing normal line",
	}, "\n")

	out, hits := RedactSecrets([]byte(input))

	if bytes.Count(out, []byte{'\n'}) != bytes.Count([]byte(input), []byte{'\n'}) {
		t.Fatalf("newline count changed: got %d, want %d\nout:\n%s",
			bytes.Count(out, []byte{'\n'}), bytes.Count([]byte(input), []byte{'\n'}), string(out))
	}

	if len(hits) < 6 {
		t.Fatalf("expected at least 6 redaction hits, got %d: %+v", len(hits), hits)
	}

	outStr := string(out)
	leaked := []string{
		"MIIEpAIBAAKCAQEA1234567890abcdef",
		"AKIAIOSFODNN7EXAMPLE",
		"ghp_1234567890abcdef1234567890abcdef1234",
		"github_pat_11ABCDEFG_0123456789abcdef0123456789",
		"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
		"sk-proj-abcdefghijklmnopqrstuvwxyz123456",
	}
	for _, secret := range leaked {
		if strings.Contains(outStr, secret) {
			t.Errorf("redacted output still contains secret %q", secret)
		}
	}

	if !strings.Contains(outStr, "[REDACTED:") {
		t.Errorf("expected [REDACTED:...] marker in output:\n%s", outStr)
	}

	// Verify line 11 is still on line 11 (index 10).
	lines := strings.Split(outStr, "\n")
	if len(lines) != 11 {
		t.Fatalf("expected 11 lines, got %d", len(lines))
	}
	if lines[10] != "line 11: trailing normal line" {
		t.Errorf("line 11 shifted or corrupted: %q", lines[10])
	}
}
