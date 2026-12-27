package truststore

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrustVerifyRevoke(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	const repoURL = "https://example.invalid/repo"
	if ok, err := store.Verify("repo", "official", repoURL); err != nil || ok {
		t.Fatalf("empty store Verify = %v, %v", ok, err)
	}
	if err := store.Trust("repo", "official", repoURL); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify("repo", "official", repoURL); err != nil || !ok {
		t.Fatalf("Verify after Trust = %v, %v", ok, err)
	}
	if ok, err := store.Verify("repo", "official", ""); err != nil || ok {
		t.Fatalf("Verify with empty URL = %v, %v; want rejected", ok, err)
	}
	if ok, err := store.Verify("repo", "official", "https://evil.invalid/repo"); err != nil || ok {
		t.Fatalf("Verify with wrong URL = %v, %v", ok, err)
	}
	if ok, err := VerifyExisting(path, "repo", "official", repoURL); err != nil || !ok {
		t.Fatalf("VerifyExisting exact URL = %v, %v", ok, err)
	}
	if ok, err := VerifyExisting(path, "repo", "official", ""); err != nil || ok {
		t.Fatalf("VerifyExisting empty URL = %v, %v; want rejected", ok, err)
	}
	if err := store.Trust("repo", "localrepo", ""); err == nil {
		t.Fatal("Trust accepted an empty URL")
	}
	if err := store.Trust("repo", "localrepo", "   "); err == nil {
		t.Fatal("Trust accepted a whitespace URL")
	}
	if err := store.Trust("repo", "localrepo", "https://example.invalid/repo\nnext"); err == nil {
		t.Fatal("Trust accepted a control character in URL")
	}
	if err := store.Trust("repo", "localrepo", "https://example.invalid/repo with space"); err == nil {
		t.Fatal("Trust accepted whitespace in URL")
	}
	if err := store.Revoke("repo", "official"); err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify("repo", "official", repoURL); err != nil || ok {
		t.Fatalf("Verify after Revoke = %v, %v", ok, err)
	}
}

func TestTrustStoreRejectsLegacyRecordWithoutURL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	legacy := `{"version":2,"records":{"repo:localrepo":{"kind":"repo","name":"localrepo","trustedAt":"2026-10-18T00:00:00Z"}}}`
	if err := os.WriteFile(path, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("Open accepted a record without URL")
	}
	if ok, err := VerifyExisting(path, "repo", "localrepo", "https://example.invalid/repo"); err == nil || ok {
		t.Fatalf("VerifyExisting URL-less record = %v, %v; want error", ok, err)
	}
}

func TestTrustStoreFailsClosedOnCorruption(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(path, []byte(`{"version":2,"records":`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("Open accepted a corrupt trust store")
	}
	if ok, err := VerifyExisting(path, "repo", "official", "https://example.invalid/repo"); err == nil || ok {
		t.Fatalf("VerifyExisting corrupt store = %v, %v; want error", ok, err)
	}
}

func TestTrustStoreRejectsUnsupportedVersions(t *testing.T) {
	for _, raw := range []string{
		`{"version":1,"records":{"repo:official@abc":{"kind":"repo","name":"official","commit":"abc","trustedAt":"2026-10-18T00:00:00Z"}}}`,
		`{"version":3,"records":{"repo:official":{"kind":"repo","name":"official","url":"https://example.invalid/repo","trustedAt":"2026-10-18T00:00:00Z"}}}`,
	} {
		path := filepath.Join(t.TempDir(), "trust.json")
		if err := os.WriteFile(path, []byte(raw), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "unsupported version") {
			t.Fatalf("Open(%s) = %v, want unsupported version error", raw, err)
		}
		if ok, err := VerifyExisting(path, "repo", "official", "https://example.invalid/repo"); err == nil || ok {
			t.Fatalf("VerifyExisting(%s) = %v, %v; want error", raw, ok, err)
		}
	}
}

func TestTrustStoreRejectsOldVersionWithBadJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	if err := os.WriteFile(path, []byte(`{"version":1,"records":`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("Open accepted malformed JSON")
	}
}

func TestTrustRequiresKindAndNameAndURL(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Trust("", "official", "https://example.invalid/repo"); err == nil {
		t.Fatal("Trust accepted an empty kind")
	}
	if err := store.Trust("repo", "", "https://example.invalid/repo"); err == nil {
		t.Fatal("Trust accepted an empty name")
	}
	if err := store.Trust("repo", "official", ""); err == nil {
		t.Fatal("Trust accepted an empty URL")
	}
	if err := store.Trust("repo:bad", "official", "https://example.invalid/repo"); err == nil {
		t.Fatal("Trust accepted ':' in kind")
	}
}

func TestTrustStoreRejectsMismatchedRecordKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	data := `{"version":2,"records":{"repo:other":{"kind":"repo","name":"official","url":"https://example.invalid/repo","trustedAt":"2026-10-18T00:00:00Z"}}}`
	if err := os.WriteFile(path, []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil {
		t.Fatal("Open accepted a mismatched record key")
	}
}

func TestTrustURLValidationRejectsControlAndWhitespace(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "trust.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", " ", "\t", "https://example.invalid/repo ", " https://example.invalid/repo", "https://example.invalid/repo\n", "https://example.invalid/repo\x00", "https://example.invalid/repo\x7f"} {
		if err := store.Trust("repo", "official", bad); err == nil {
			t.Errorf("Trust accepted URL %q", bad)
		}
	}
	if err := store.Trust("repo", "official", "https://example.invalid/repo"); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(filepath.Dir(store.path), "trust.json"))
	if strings.Contains(string(raw), "official") && !strings.Contains(string(raw), "https://example.invalid/repo") {
		t.Fatalf("trust URL missing from store: %s", raw)
	}
}
