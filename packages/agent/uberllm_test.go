package agent

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/provider"
	"github.com/patriceckhart/zot/packages/provider/auth"
)

func TestMartLLMPreservesRoutedSelection(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("MARTLLM_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	for _, id := range []string{"z-ai/glm-5.3", "vendor/new-model"} {
		if err := SaveConfig(Config{Provider: "martllm", Model: id}); err != nil {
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
			r, err := Resolve(Args{Provider: "martllm", Model: explicit, CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
			if err != nil {
				t.Fatal(err)
			}
			if r.Model != id || r.Provider != "martllm" {
				t.Errorf("resolved %s/%s, want martllm/%s", r.Provider, r.Model, id)
			}
			if r.MaxOutput != 4096 {
				t.Errorf("fallback output limit = %d, want 4096", r.MaxOutput)
			}
			if r.Credential != "test-key" || r.NewClient().Name() != "martllm" {
				t.Error("provider credential or client wiring is incorrect")
			}
		}
	}
}

func TestMartLLMDefaultResolvesOffline(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("MARTLLM_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	r, err := Resolve(Args{Provider: "martllm", CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != "deepseek/deepseek-v4-flash" || r.BaseURL != "https://api.martllm.com/v1" {
		t.Errorf("resolved %s at %s", r.Model, r.BaseURL)
	}
	if envVarName("martllm") != "MARTLLM" || provider.ProviderLabel("martllm") != "MartLLM" {
		t.Error("provider naming is incorrect")
	}
}

func TestMartLLMRefreshGatesPublicCatalogOnCredential(t *testing.T) {
	for _, freshCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("fresh-shared-cache=%t", freshCache), func(t *testing.T) {
			t.Setenv("ZOT_HOME", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			t.Setenv("PATH", t.TempDir())
			for _, name := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "KIMI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY", "GONDOLA_API_KEY", "YOLO_AUTO_API_KEY", "CHEAPER_INFERENCE_API_KEY", "OPPER_API_KEY", "RUNCRATE_API_KEY", "CLOUDGPU_API_KEY", "MARTLLM_API_KEY", "UBERLLM_API_KEY", "IMPACT_RELAY_API_KEY", "ATLASCLOUD_API_KEY", "ATLARA_API_KEY", "QUICKSILVERPRO_API_KEY",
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
				if r.URL.Host != "api.martllm.com" || r.URL.Path != "/v1/models" {
					return nil, fmt.Errorf("unexpected discovery request: %s", r.URL)
				}
				calls++
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"z-ai/glm-5.3","display_name":"GLM 5.3","type":"chat","available":true,"input_modalities":["text"],"output_modalities":["text"],"context_length":200000,"max_output_tokens":131072,"supports_tools":true,"supports_reasoning":true,"pricing":{"input_usd":0.5,"output_usd":2.2}}]}`))}, nil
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
			t.Setenv("MARTLLM_API_KEY", "test-key")
			refreshModels()
			if calls != 1 {
				t.Fatalf("discovery calls = %d, want 1", calls)
			}
			m, err := provider.FindModel("martllm", "z-ai/glm-5.3")
			if err != nil {
				t.Fatal(err)
			}
			if m.ContextWindow != 200000 || m.MaxOutput != 131072 || !m.Reasoning || m.PriceInput != 0.5 || m.Source != "live" {
				t.Errorf("discovered metadata = %+v", m)
			}
			refreshModels()
			if calls != 1 {
				t.Errorf("discovery calls with a cached MartLLM catalog = %d, want 1", calls)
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

// UberLLM renamed itself to MartLLM. The former provider id, environment
// variable, saved config, and stored key must keep resolving to MartLLM.
func TestUberLLMIDResolvesToMartLLM(t *testing.T) {
	resolveOld := func(t *testing.T) Resolved {
		t.Helper()
		r, err := Resolve(Args{Provider: "uberllm", Model: "deepseek/deepseek-v4-flash", CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
		if err != nil {
			t.Fatal(err)
		}
		if r.Provider != "martllm" || r.Model != "deepseek/deepseek-v4-flash" || r.BaseURL != "https://api.martllm.com/v1" || r.NewClient().Name() != "martllm" {
			t.Errorf("resolved %s/%s at %s, want martllm/deepseek/deepseek-v4-flash at https://api.martllm.com/v1", r.Provider, r.Model, r.BaseURL)
		}
		return r
	}
	isolate := func(t *testing.T) {
		t.Helper()
		t.Setenv("ZOT_HOME", t.TempDir())
		t.Setenv("MARTLLM_API_KEY", "")
		t.Setenv("UBERLLM_API_KEY", "")
		provider.SetLiveModels(nil)
		t.Cleanup(func() { provider.SetLiveModels(nil) })
	}

	t.Run("old env var", func(t *testing.T) {
		isolate(t)
		t.Setenv("UBERLLM_API_KEY", "old-key")
		if r := resolveOld(t); r.Credential != "old-key" {
			t.Error("UBERLLM_API_KEY was not used")
		}
		t.Setenv("MARTLLM_API_KEY", "new-key")
		if r := resolveOld(t); r.Credential != "new-key" {
			t.Error("MARTLLM_API_KEY does not take precedence over UBERLLM_API_KEY")
		}
	})

	t.Run("saved config", func(t *testing.T) {
		isolate(t)
		t.Setenv("MARTLLM_API_KEY", "test-key")
		if err := SaveConfig(Config{Provider: "uberllm", Model: "deepseek/deepseek-v4-flash", QuickModelShortcuts: []QuickModelShortcut{{Provider: "uberllm", Model: "deepseek/deepseek-v4-flash"}}}); err != nil {
			t.Fatal(err)
		}
		ValidateAndRepairConfig()
		cfg, err := LoadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Provider != "martllm" || cfg.Model != "deepseek/deepseek-v4-flash" || cfg.QuickModelShortcuts[0].Provider != "martllm" {
			t.Errorf("saved config = %+v, want provider martllm with its model kept", cfg)
		}
		r, err := Resolve(Args{CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
		if err != nil {
			t.Fatal(err)
		}
		if r.Provider != "martllm" || r.Model != "deepseek/deepseek-v4-flash" {
			t.Errorf("resolved %s/%s from saved config", r.Provider, r.Model)
		}
	})

	t.Run("stored key", func(t *testing.T) {
		isolate(t)
		if err := AuthStoreFor().SetAPIKey("uberllm", "stored-key"); err != nil {
			t.Fatal(err)
		}
		if r := resolveOld(t); r.Credential != "stored-key" {
			t.Error("key stored under uberllm was not used")
		}
		creds, err := AuthStoreFor().Load()
		if err != nil {
			t.Fatal(err)
		}
		if creds.Method("martllm") != "apikey" {
			t.Error("key stored under uberllm is not reported as a martllm login")
		}
		if !auth.SupportsAPIKeyLogin("uberllm") {
			t.Error("auth set uberllm is no longer accepted")
		}
	})
}
