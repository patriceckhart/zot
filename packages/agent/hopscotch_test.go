package agent

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/provider"
)

func TestHopscotchPreservesRoutedSelection(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("HOPSCOTCH_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	for _, id := range []string{"moonshot-kimi/kimi-k3.1-pro", "vendor/new-model"} {
		if err := SaveConfig(Config{Provider: "hopscotch", Model: id}); err != nil {
			t.Fatal(err)
		}
		ValidateAndRepairConfig()
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Model != id {
			t.Errorf("saved model = %q, want %q", cfg.Model, id)
		}
		for _, explicit := range []string{"", id} {
			r, err := Resolve(Args{Provider: "hopscotch", Model: explicit, CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
			if err != nil {
				t.Fatal(err)
			}
			if r.Model != id || r.Provider != "hopscotch" {
				t.Errorf("resolved %s/%s, want hopscotch/%s", r.Provider, r.Model, id)
			}
			if r.MaxOutput != 4096 {
				t.Errorf("fallback output limit = %d, want 4096", r.MaxOutput)
			}
			if r.Credential != "test-key" || r.NewClient().Name() != "hopscotch" {
				t.Error("provider credential or client wiring is incorrect")
			}
		}
	}
}

func TestHopscotchDefaultResolvesOffline(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("HOPSCOTCH_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	r, err := Resolve(Args{Provider: "hopscotch", CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != "z-ai/glm-5.3" || r.BaseURL != "https://api.hopscotchlabs.ai/v1" {
		t.Errorf("resolved %s at %s", r.Model, r.BaseURL)
	}
	// A bare ID is rejected by the API, so it falls back to the default.
	r, err = Resolve(Args{Provider: "hopscotch", Model: "glm-5.3", CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
	if err == nil && r.Model == "glm-5.3" {
		t.Error("bare model ID was preserved")
	}
	if envVarName("hopscotch") != "HOPSCOTCH" || provider.ProviderLabel("hopscotch") != "Hopscotch" {
		t.Error("provider naming is incorrect")
	}
}

func TestHopscotchRefreshRequiresCredentialAndDropsStaleKeyModels(t *testing.T) {
	for _, freshCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("fresh-shared-cache=%t", freshCache), func(t *testing.T) {
			t.Setenv("ZOT_HOME", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			t.Setenv("PATH", t.TempDir())
			for _, name := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "KIMI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY", "GONDOLA_API_KEY", "YOLO_AUTO_API_KEY", "CHEAPER_INFERENCE_API_KEY", "OPPER_API_KEY", "RUNCRATE_API_KEY", "CLOUDGPU_API_KEY", "MARTLLM_API_KEY", "UBERLLM_API_KEY", "ATLASCLOUD_API_KEY", "ATLARA_API_KEY", "HOPSCOTCH_API_KEY", "IMPACT_RELAY_API_KEY",
				"AWS_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_BEARER_TOKEN_BEDROCK"} {
				t.Setenv(name, "")
			}
			provider.SetLiveModels(nil)
			original := http.DefaultTransport
			t.Cleanup(func() {
				http.DefaultTransport = original
				provider.SetLiveModels(nil)
				provider.ClearHopscotchModels()
			})
			calls := 0
			http.DefaultTransport = yoloAutoTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.Host != "api.hopscotchlabs.ai" || r.URL.Path != "/v1/models" {
					return nil, fmt.Errorf("unexpected discovery request: %s", r.URL)
				}
				if r.Header.Get("Authorization") != "Bearer test-key" {
					return &http.Response{StatusCode: http.StatusUnauthorized, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
				}
				calls++
				body := `{"data":[{"id":"vendor/account-model","uniblock":{"context_window_tokens":200000,"max_output_tokens":32000,"endpoint_families":["chat_completions"]}},{"id":"vendor/embed","uniblock":{"endpoint_families":["embeddings"]}}]}`
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
			})

			fetchedAt := time.Now().UTC().Add(-time.Hour)
			if freshCache {
				if err := provider.SaveCache(ModelCachePath(), provider.ModelCache{
					FetchedAt: fetchedAt,
					Models:    []provider.Model{{Provider: "openai", ID: "cached-model"}},
				}); err != nil {
					t.Fatal(err)
				}
			}
			refreshModels()
			if calls != 0 {
				t.Fatalf("discovery calls without a credential = %d, want 0", calls)
			}
			t.Setenv("HOPSCOTCH_API_KEY", "test-key")
			refreshModels()
			if calls != 1 {
				t.Fatalf("discovery calls = %d, want 1", calls)
			}
			m, err := provider.FindModel("hopscotch", "vendor/account-model")
			if err != nil {
				t.Fatal(err)
			}
			if m.ContextWindow != 200000 || m.MaxOutput != 32000 || m.Reasoning || m.Source != "live" {
				t.Errorf("discovered metadata = %+v", m)
			}
			if _, err := provider.FindModel("hopscotch", "vendor/embed"); err == nil {
				t.Error("embedding model was listed")
			}
			cached, err := provider.LoadCache(ModelCachePath())
			if err != nil {
				t.Fatal(err)
			}
			for _, model := range cached.Models {
				if model.Provider == "hopscotch" {
					t.Fatalf("credential-scoped Hopscotch model persisted: %q", model.ID)
				}
			}
			t.Setenv("HOPSCOTCH_API_KEY", "")
			refreshModels()
			if calls != 1 {
				t.Errorf("discovery calls after logout = %d, want 1", calls)
			}
			if m, err := provider.FindModel("hopscotch", "vendor/account-model"); err == nil {
				t.Errorf("stale model survived logout: %+v", m)
			}
			if freshCache {
				if _, err := provider.FindModel("openai", "cached-model"); err != nil {
					t.Errorf("unrelated cached model was lost: %v", err)
				}
			}
		})
	}
}
