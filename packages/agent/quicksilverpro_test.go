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

func TestQuickSilverProPreservesPlainSelection(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("QUICKSILVERPRO_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	for _, id := range []string{"gpt-5.4-mini", "new-model"} {
		if err := SaveConfig(Config{Provider: "quicksilverpro", Model: id}); err != nil {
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
			r, err := Resolve(Args{Provider: "quicksilverpro", Model: explicit, CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
			if err != nil {
				t.Fatal(err)
			}
			if r.Model != id || r.Provider != "quicksilverpro" {
				t.Errorf("resolved %s/%s, want quicksilverpro/%s", r.Provider, r.Model, id)
			}
			if r.MaxOutput != 4096 {
				t.Errorf("fallback output limit = %d, want 4096", r.MaxOutput)
			}
			if r.Credential != "test-key" || r.NewClient().Name() != "quicksilverpro" {
				t.Error("provider credential or client wiring is incorrect")
			}
		}
	}
}

func TestQuickSilverProDefaultResolvesOffline(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("QUICKSILVERPRO_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	r, err := Resolve(Args{Provider: "quicksilverpro", CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != "deepseek-v4.1-flash-1214" || r.BaseURL != "https://api.quicksilverpro.io/v1" {
		t.Errorf("resolved %s at %s", r.Model, r.BaseURL)
	}
	if envVarName("quicksilverpro") != "QUICKSILVERPRO" || provider.ProviderLabel("quicksilverpro") != "QuickSilver Pro" {
		t.Error("provider naming is incorrect")
	}
}

func TestQuickSilverProRefreshRequiresCredentialAndDropsStaleKeyModels(t *testing.T) {
	for _, freshCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("fresh-shared-cache=%t", freshCache), func(t *testing.T) {
			t.Setenv("ZOT_HOME", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			t.Setenv("PATH", t.TempDir())
			for _, name := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "KIMI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY", "GONDOLA_API_KEY", "YOLO_AUTO_API_KEY", "CHEAPER_INFERENCE_API_KEY", "OPPER_API_KEY", "RUNCRATE_API_KEY", "CLOUDGPU_API_KEY", "MARTLLM_API_KEY", "UBERLLM_API_KEY", "ATLASCLOUD_API_KEY", "ATLARA_API_KEY", "QUICKSILVERPRO_API_KEY", "IMPACT_RELAY_API_KEY",
				"AWS_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_BEARER_TOKEN_BEDROCK"} {
				t.Setenv(name, "")
			}
			provider.SetLiveModels(nil)
			original := http.DefaultTransport
			t.Cleanup(func() {
				http.DefaultTransport = original
				provider.SetLiveModels(nil)
			})
			calls := 0
			http.DefaultTransport = yoloAutoTestTransport(func(r *http.Request) (*http.Response, error) {
				body := `{"data":[{"id":"glm-5.4","context_length":200000,"supported_apis":["chat.completions"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}}]}`
				switch r.URL.String() {
				case "https://api.quicksilverpro.io/v1/models":
					if r.Header.Get("Authorization") != "Bearer test-key" {
						return &http.Response{StatusCode: http.StatusUnauthorized, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{}`))}, nil
					}
					calls++
				case "https://quicksilverpro.io/pricing.json":
					body = `{"models":[{"id":"glm-5.4","capabilities":["reasoning"],"max_output_tokens":131072,"input_per_1m":0.5}]}`
				default:
					return nil, fmt.Errorf("unexpected discovery request: %s", r.URL)
				}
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
			t.Setenv("QUICKSILVERPRO_API_KEY", "test-key")
			refreshModels()
			if calls != 1 {
				t.Fatalf("discovery calls = %d, want 1", calls)
			}
			m, err := provider.FindModel("quicksilverpro", "glm-5.4")
			if err != nil {
				t.Fatal(err)
			}
			if m.ContextWindow != 200000 || m.MaxOutput != 131072 || !m.Reasoning || m.PriceInput != 0.5 || m.Source != "live" {
				t.Errorf("discovered metadata = %+v", m)
			}
			cached, err := provider.LoadCache(ModelCachePath())
			if err != nil {
				t.Fatal(err)
			}
			for _, model := range cached.Models {
				if model.Provider == "quicksilverpro" {
					t.Fatalf("credential-scoped QuickSilver Pro model persisted: %q", model.ID)
				}
			}
			// The key-scoped catalog is refreshed independently of the shared
			// cache, and models from a removed key are not carried over.
			refreshModels()
			if calls != 2 {
				t.Errorf("discovery calls on second refresh = %d, want 2", calls)
			}
			t.Setenv("QUICKSILVERPRO_API_KEY", "")
			refreshModels()
			if calls != 2 {
				t.Errorf("discovery calls after logout = %d, want 2", calls)
			}
			if m, err := provider.FindModel("quicksilverpro", "glm-5.4"); err == nil {
				t.Errorf("stale model survived logout: %+v", m)
			}
			if freshCache {
				if _, err := provider.FindModel("openai", "cached-model"); err != nil {
					t.Errorf("unrelated cached model was lost: %v", err)
				}
				cached, err := provider.LoadCache(ModelCachePath())
				if err != nil {
					t.Fatal(err)
				}
				if !cached.FetchedAt.Equal(fetchedAt) {
					t.Errorf("shared cache timestamp = %v, want %v", cached.FetchedAt, fetchedAt)
				}
			}
		})
	}
}
