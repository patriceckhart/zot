package modes

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/patriceckhart/zot/packages/provider"
	"github.com/patriceckhart/zot/packages/provider/auth"
)

func TestLogoutAtlaraClearsAccountModels(t *testing.T) {
	for _, target := range []string{"atlara", "all"} {
		t.Run(target, func(t *testing.T) {
			store := auth.NewStore(filepath.Join(t.TempDir(), "auth.json"))
			if err := store.SetAPIKey("atlara", "test-key"); err != nil {
				t.Fatal(err)
			}
			const id = "account-model"
			generation := provider.AtlaraModelGeneration()
			models := []provider.Model{{Provider: "atlara", ID: id}}
			provider.PublishAtlaraModels(generation, models)
			t.Cleanup(provider.ClearAtlaraModels)
			i := NewInteractive(InteractiveConfig{AuthManager: auth.NewManager(store)})
			i.doLogout(target)
			if i.statusErr != "" {
				t.Fatal(i.statusErr)
			}
			if _, err := provider.FindModel("atlara", id); err == nil {
				t.Fatal("account model survived logout")
			}
			provider.PublishAtlaraModels(generation, models)
			if _, err := provider.FindModel("atlara", id); err == nil {
				t.Fatal("in-flight discovery restored the old account model")
			}
			if _, err := provider.FindModel("atlara", "DeepSeek-V4.1-Flash"); err != nil {
				t.Fatalf("offline seed missing: %v", err)
			}
		})
	}
}

func TestLogoutHopscotchClearsAccountModels(t *testing.T) {
	for _, target := range []string{"hopscotch", "all"} {
		t.Run(target, func(t *testing.T) {
			store := auth.NewStore(filepath.Join(t.TempDir(), "auth.json"))
			if err := store.SetAPIKey("hopscotch", "test-key"); err != nil {
				t.Fatal(err)
			}
			const id = "vendor/account-model"
			generation := provider.HopscotchModelGeneration()
			models := []provider.Model{{Provider: "hopscotch", ID: id}}
			provider.PublishHopscotchModels(generation, models)
			t.Cleanup(provider.ClearHopscotchModels)
			i := NewInteractive(InteractiveConfig{AuthManager: auth.NewManager(store)})
			i.doLogout(target)
			if i.statusErr != "" {
				t.Fatal(i.statusErr)
			}
			if _, err := provider.FindModel("hopscotch", id); err == nil {
				t.Fatal("account model survived logout")
			}
			provider.PublishHopscotchModels(generation, models)
			if _, err := provider.FindModel("hopscotch", id); err == nil {
				t.Fatal("in-flight discovery restored the old account model")
			}
			if _, err := provider.FindModel("hopscotch", "z-ai/glm-5.3"); err != nil {
				t.Fatalf("offline seed missing: %v", err)
			}
		})
	}
}

func TestLogoutStoredCustomProvider(t *testing.T) {
	for _, target := range []string{"removed-custom", "all", ""} {
		t.Run("target="+target, func(t *testing.T) {
			store := auth.NewStore(filepath.Join(t.TempDir(), "auth.json"))
			if err := store.SetAPIKey("removed-custom", "test-key"); err != nil {
				t.Fatal(err)
			}
			if err := store.SetEndpointCredential("another-custom", "http://localhost:8080", ""); err != nil {
				t.Fatal(err)
			}
			i := NewInteractive(InteractiveConfig{AuthManager: auth.NewManager(store)})
			i.openLogoutDialog()
			found := false
			for _, item := range i.logoutDialog.items {
				if item.target == "removed-custom" {
					found = true
				}
			}
			if !found {
				t.Fatal("stored custom provider missing from logout picker")
			}

			i.doLogout(target)
			if i.statusErr != "" {
				t.Fatalf("logout failed: %s", i.statusErr)
			}
			creds, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if creds.Has("removed-custom") {
				t.Fatal("custom credentials remain after logout")
			}
			if want := target == "removed-custom"; creds.Has("another-custom") != want {
				t.Fatalf("other custom credentials present = %v, want %v", creds.Has("another-custom"), want)
			}
		})
	}
}

func TestLogoutOpenAICredentialSeparation(t *testing.T) {
	for _, target := range []string{"openai", "openai-codex", "all"} {
		t.Run(target, func(t *testing.T) {
			store := auth.NewStore(filepath.Join(t.TempDir(), "auth.json"))
			if err := store.SetAPIKey("openai", "test-key"); err != nil {
				t.Fatal(err)
			}
			if err := store.SetOAuth("openai", auth.OAuthToken{AccessToken: "test-token"}); err != nil {
				t.Fatal(err)
			}
			i := NewInteractive(InteractiveConfig{AuthManager: auth.NewManager(store)})
			i.doLogout(target)
			if i.statusErr != "" {
				t.Fatalf("logout failed: %s", i.statusErr)
			}
			creds, err := store.Load()
			if err != nil {
				t.Fatal(err)
			}
			if got, want := creds.OpenAI.APIKey != "", target == "openai-codex"; got != want {
				t.Fatalf("API key present = %v, want %v", got, want)
			}
			if got, want := creds.OpenAI.OAuth != nil, target == "openai"; got != want {
				t.Fatalf("OAuth present = %v, want %v", got, want)
			}
		})
	}
}

func TestLogoutUnknownProvider(t *testing.T) {
	store := auth.NewStore(filepath.Join(t.TempDir(), "auth.json"))
	i := NewInteractive(InteractiveConfig{AuthManager: auth.NewManager(store)})
	i.doLogout("not-stored")
	if i.statusErr != "unknown provider: not-stored" {
		t.Fatalf("unexpected error: %q", i.statusErr)
	}
}

func TestLogoutUnreadableStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "auth.json")
	if err := os.WriteFile(path, []byte("invalid JSON"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{"removed-custom", "all"} {
		i := NewInteractive(InteractiveConfig{AuthManager: auth.NewManager(auth.NewStore(path))})
		i.doLogout(target)
		if !strings.Contains(i.statusErr, "read auth store:") {
			t.Fatalf("target %q: unexpected error: %q", target, i.statusErr)
		}
	}
}
