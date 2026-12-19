package truststore

import (
	"encoding/json"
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
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify("repo", "localrepo", "https://example.invalid/repo"); err != nil || ok {
		t.Fatalf("legacy URL-less record Verify = %v, %v; want rejected", ok, err)
	}
	if ok, err := store.Verify("repo", "localrepo", ""); err != nil || ok {
		t.Fatalf("legacy URL-less record with empty query = %v, %v; want rejected", ok, err)
	}
	if ok, err := VerifyExisting(path, "repo", "localrepo", "https://example.invalid/repo"); err != nil || ok {
		t.Fatalf("legacy VerifyExisting = %v, %v; want rejected", ok, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != legacy {
		t.Fatalf("read-only verification rewrote legacy trust store:\n%s", raw)
	}
	if err := store.Revoke("repo", "localrepo"); err != nil {
		t.Fatalf("revoking a legacy record must still work: %v", err)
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

func TestTrustStoreIgnoresOldVersion(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	old := `{"version":1,"records":{"repo:official@abc":{"kind":"repo","name":"official","commit":"abc","trustedAt":"2026-10-18T00:00:00Z"}}}`
	if err := os.WriteFile(path, []byte(old), 0644); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify("repo", "official", "https://example.invalid/repo"); err != nil || ok {
		t.Fatalf("old trust record was accepted: %v, %v", ok, err)
	}
	if err := store.Trust("repo", "official", "https://example.invalid/repo"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if data.Version != Version {
		t.Fatalf("trust store version = %d, want %d", data.Version, Version)
	}
}

func TestTrustStoreTreatsNewerVersionAsEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "trust.json")
	newer := `{"version":3,"records":{"repo:official":{"kind":"repo","name":"official","url":"https://example.invalid/repo","trustedAt":"2026-10-18T00:00:00Z"}}}`
	if err := os.WriteFile(path, []byte(newer), 0644); err != nil {
		t.Fatal(err)
	}
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := store.Verify("repo", "official", "https://example.invalid/repo"); err != nil || ok {
		t.Fatalf("newer trust record was accepted: %v, %v", ok, err)
	}
	if err := store.Trust("repo", "official", "https://example.invalid/repo"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var data struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatal(err)
	}
	if data.Version != Version {
		t.Fatalf("trust store version = %d, want %d", data.Version, Version)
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
