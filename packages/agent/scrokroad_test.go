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

func TestScrokroadPreservesPlainSelection(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("SCROKROAD_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	for _, id := range []string{"claude-haiku-5-5", "new-model"} {
		if err := SaveConfig(Config{Provider: "scrokroad", Model: id}); err != nil {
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
			r, err := Resolve(Args{Provider: "scrokroad", Model: explicit, CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
			if err != nil {
				t.Fatal(err)
			}
			if r.Model != id || r.Provider != "scrokroad" {
				t.Errorf("resolved %s/%s, want scrokroad/%s", r.Provider, r.Model, id)
			}
			if r.MaxOutput != 4096 {
				t.Errorf("fallback output limit = %d, want 4096", r.MaxOutput)
			}
			if r.Credential != "test-key" || r.NewClient().Name() != "scrokroad" {
				t.Error("provider credential or client wiring is incorrect")
			}
		}
	}
}

func TestScrokroadDefaultResolvesOffline(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("SCROKROAD_API_KEY", "test-key")
	provider.SetLiveModels(nil)
	t.Cleanup(func() { provider.SetLiveModels(nil) })
	r, err := Resolve(Args{Provider: "scrokroad", CWD: t.TempDir(), NoTools: true, NoContextFiles: true}, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Model != "deepseek-v4.1-flash-uncensored" || r.BaseURL != "https://api.scrokroad.com/v1" {
		t.Errorf("resolved %s at %s", r.Model, r.BaseURL)
	}
	if envVarName("scrokroad") != "SCROKROAD" || provider.ProviderLabel("scrokroad") != "Scrokroad" {
		t.Error("provider naming is incorrect")
	}
}

// Adding a Scrokroad key must not change which provider an existing setup
// falls back to.
func TestScrokroadDoesNotPreemptOtherProviders(t *testing.T) {
	if last := knownProviders[len(knownProviders)-1]; last != "scrokroad" {
		t.Errorf("last fallback provider = %q, want scrokroad", last)
	}
	t.Setenv("ZOT_HOME", t.TempDir())
	if err := SetKimiCLIFallbackDisabled(true); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_OAUTH_TOKEN", "OPENAI_API_KEY", "GEMINI_API_KEY", "GOOGLE_API_KEY", "DEEPSEEK_API_KEY", "KIMI_API_KEY", "MOONSHOT_API_KEY"} {
		t.Setenv(k, "")
	}
	t.Setenv("AWS_BEARER_TOKEN_BEDROCK", "test-bedrock-token")
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("SCROKROAD_API_KEY", "test-key")
	r, err := Resolve(Args{}, true)
	if err != nil {
		t.Fatal(err)
	}
	if r.Provider != "amazon-bedrock" {
		t.Errorf("provider = %q, want amazon-bedrock", r.Provider)
	}
}

func TestScrokroadRefreshNeedsCredential(t *testing.T) {
	for _, freshCache := range []bool{false, true} {
		t.Run(fmt.Sprintf("fresh-shared-cache=%t", freshCache), func(t *testing.T) {
			t.Setenv("ZOT_HOME", t.TempDir())
			t.Setenv("HOME", t.TempDir())
			t.Setenv("PATH", t.TempDir())
			for _, name := range []string{"ANTHROPIC_API_KEY", "OPENAI_API_KEY", "KIMI_API_KEY", "GOOGLE_API_KEY", "OPENROUTER_API_KEY", "GONDOLA_API_KEY", "YOLO_AUTO_API_KEY", "CHEAPER_INFERENCE_API_KEY", "OPPER_API_KEY", "RUNCRATE_API_KEY", "CLOUDGPU_API_KEY", "MARTLLM_API_KEY", "UBERLLM_API_KEY", "IMPACT_RELAY_API_KEY", "ATLASCLOUD_API_KEY", "ATLARA_API_KEY", "SCROKROAD_API_KEY",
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
				if r.URL.Host != "api.scrokroad.com" || r.URL.Path != "/v1/models" {
					return nil, fmt.Errorf("unexpected discovery request: %s", r.URL)
				}
				if r.Header.Get("Authorization") != "Bearer test-key" {
					t.Error("model list request is missing the key")
				}
				calls++
				return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"glm-5.4","display_name":"GLM 5.4","context_length":200000,"supported_parameters":["tools","reasoning_effort"],"pricing":{"prompt":"0.0000005","completion":"0.0000022"},"architecture":{"input_modalities":["text"]},"scrokroad":{"max_output_tokens":131072,"supports_tools":true}}]}`))}, nil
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
			t.Setenv("SCROKROAD_API_KEY", "test-key")
			refreshModels()
			if calls != 1 {
				t.Fatalf("discovery calls = %d, want 1", calls)
			}
			m, err := provider.FindModel("scrokroad", "glm-5.4")
			if err != nil {
				t.Fatal(err)
			}
			if m.ContextWindow != 200000 || m.MaxOutput != 32768 || !m.Reasoning || m.PriceInput != 0.5 || m.Source != "live" {
				t.Errorf("discovered metadata = %+v", m)
			}
			refreshModels()
			if calls != 1 {
				t.Errorf("discovery calls with a cached Scrokroad catalog = %d, want 1", calls)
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
