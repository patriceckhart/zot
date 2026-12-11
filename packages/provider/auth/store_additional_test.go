package auth

import (
	"path/filepath"
	"testing"
)

func TestStoreEndpointCredentialAllowsOptionalAPIKey(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "auth.json"))
	if err := store.SetEndpointCredential("llama.cpp", "http://127.0.0.1:8080", ""); err != nil {
		t.Fatal(err)
	}
	baseURL, key, err := store.EndpointCredential("llama.cpp")
	if err != nil {
		t.Fatal(err)
	}
	if baseURL != "http://127.0.0.1:8080" || key != "" {
		t.Fatalf("endpoint = (%q, %q)", baseURL, key)
	}
	creds, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if !creds.Has("llama.cpp") || creds.Method("llama.cpp") != "apikey" {
		t.Fatalf("stored credentials not recognized: %+v", creds.AdditionalAPIKeyCreds)
	}
}

func TestStoreAdditionalAPIKeyClear(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "auth.json"))
	if err := store.SetAPIKey("groq", "gsk_test"); err != nil {
		t.Fatal(err)
	}
	creds, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := creds.Method("groq"); got != "apikey" {
		t.Fatalf("method before clear=%q", got)
	}
	if err := store.Clear("groq"); err != nil {
		t.Fatal(err)
	}
	creds, err = store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := creds.Method("groq"); got != "" {
		t.Fatalf("method after clear=%q", got)
	}
	if len(creds.AdditionalAPIKeyCreds) != 0 {
		t.Fatalf("additional creds not cleared: %+v", creds.AdditionalAPIKeyCreds)
	}
}

// UberLLM renamed itself to MartLLM. A key saved under the former id is used
// as the martllm key, and is dropped when martllm already has its own.
func TestStoreMigratesRenamedProvider(t *testing.T) {
	store := NewStore(filepath.Join(t.TempDir(), "auth.json"))
	if err := store.saveLocked(Credentials{AdditionalAPIKeyCreds: map[string]ProviderCreds{"uberllm": {APIKey: "old-key"}}}); err != nil {
		t.Fatal(err)
	}
	creds, err := store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if creds.Has("uberllm") || creds.AdditionalAPIKeyCreds["martllm"].APIKey != "old-key" {
		t.Fatalf("uberllm key not moved to martllm: %+v", creds.AdditionalAPIKeyCreds)
	}
	if err := store.SetAPIKey("groq", "gsk_test"); err != nil {
		t.Fatal(err)
	}
	creds, err = store.Load()
	if err != nil {
		t.Fatal(err)
	}
	if creds.AdditionalAPIKeyCreds["martllm"].APIKey != "old-key" {
		t.Fatalf("migrated key lost on save: %+v", creds.AdditionalAPIKeyCreds)
	}

	both := NewStore(filepath.Join(t.TempDir(), "auth.json"))
	if err := both.saveLocked(Credentials{AdditionalAPIKeyCreds: map[string]ProviderCreds{
		"martllm": {APIKey: "new-key"}, "uberllm": {APIKey: "old-key"},
	}}); err != nil {
		t.Fatal(err)
	}
	creds, err = both.Load()
	if err != nil {
		t.Fatal(err)
	}
	if creds.Has("uberllm") || creds.AdditionalAPIKeyCreds["martllm"].APIKey != "new-key" {
		t.Fatalf("martllm key was replaced by the former id's key: %+v", creds.AdditionalAPIKeyCreds)
	}
	if err := both.SetAPIKey("uberllm", "replacement"); err != nil {
		t.Fatal(err)
	}
	creds, err = both.Load()
	if err != nil || creds.AdditionalAPIKeyCreds["martllm"].APIKey != "replacement" {
		t.Fatal("legacy id did not replace the canonical key")
	}
	if err := both.Clear("uberllm"); err != nil {
		t.Fatal(err)
	}
	creds, err = both.Load()
	if err != nil || creds.Has("martllm") {
		t.Fatal("legacy id did not clear the canonical key")
	}
	if CurrentProviderID("uberllm") != "martllm" || CurrentProviderID("groq") != "groq" || !SupportsAPIKeyLogin("uberllm") {
		t.Fatal("renamed provider id is not accepted for login")
	}
}
