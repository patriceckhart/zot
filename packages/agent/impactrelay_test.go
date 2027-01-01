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

func TestImpactRelayPreservesPlainSelection(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("IMPACT_RELAY_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	for _, id := range []string{"claude-haiku-5-5", "new-model"} {
		if err := SaveConfig(Config{Provider: "impact-relay", Model: id}); err != nil {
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
			r, err := Resolve(Args{Provider: "impact-relay", Model: explicit, CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
			if err != nil {
				t.Fatal(err)
			}
			if r.Model != id || r.Provider != "impact-relay" {
				t.Errorf("resolved %s/%s, want impact-relay/%s", r.Provider, r.Model, id)
			}
			if r.MaxOutput != 4096 {
				t.Errorf("fallback output limit = %d, want 4096", r.MaxOutput)
			}
			if r.Credential != "test-key" || r.NewClient().Name() != "impact-relay" {
				t.Error("provider credential or client wiring is incorrect")
			}
		}
	}
}

func TestImpactRelayDefaultResolvesOffline(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("IMPACT_RELAY_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	r, err := Resolve(Args{Provider: "impact-relay", CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != "qwen3.8-27b-free" || r.BaseURL != "https://api.impact-relay.com/v1" {
		t.Errorf("resolved %s at %s", r.Model, r.BaseURL)
	}
	if envVarName("impact-relay") != "IMPACT_RELAY" || provider.ProviderLabel("impact-relay") != "Impact Relay" {
		t.Error("provider naming is incorrect")
	}
}

func TestImpactRelayRefreshGatesPublicCatalogOnCredential(t *testing.T) {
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
				if r.URL.Host != "api.impact-relay.com" || r.URL.Path != "/v1/models" {
					return nil, fmt.Errorf("unexpected discovery request: %s", r.URL)
				}
				calls++
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"glm-5.4","display_name":"GLM 5.4","context_length":200000,"max_output_tokens":131072,"capabilities":["reasoning","tools"],"pricing":{"input":0.5,"output":2.2},"architecture":{"input_modalities":["text"],"output_modalities":["text"]}}]}`))}, nil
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
			t.Setenv("IMPACT_RELAY_API_KEY", "test-key")
			refreshModels()
			if calls != 1 {
				t.Fatalf("discovery calls = %d, want 1", calls)
			}
			m, err := provider.FindModel("impact-relay", "glm-5.4")
			if err != nil {
				t.Fatal(err)
			}
			if m.ContextWindow != 200000 || m.MaxOutput != 131072 || !m.Reasoning || m.PriceInput != 0.5 || m.Source != "live" {
				t.Errorf("discovered metadata = %+v", m)
			}
			refreshModels()
			if calls != 1 {
				t.Errorf("discovery calls with a cached Impact Relay catalog = %d, want 1", calls)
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
