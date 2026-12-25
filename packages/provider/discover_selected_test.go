package provider

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
)

func TestDiscoverSelectedModelsAPIKeyIsolation(t *testing.T) {
	for _, tc := range []struct {
		provider, basePath, path, header, body string
	}{
		{"anthropic", "/anthropic", "/anthropic/v1/models", "x-api-key", `{"data":[{"id":"claude-synthetic"}]}`},
		{"openai", "/openai", "/openai/v1/models", "Authorization", `{"data":[{"id":"gpt-synthetic"}]}`},
		{"openai", "/openai/v1/", "/openai/v1/models", "Authorization", `{"data":[{"id":"gpt-synthetic"}]}`},
		{"anthropic", "/anthropic/v1/", "/anthropic/v1/models", "x-api-key", `{"data":[{"id":"claude-synthetic"}]}`},
		{"google", "/google/v1beta", "/google/v1beta/models", "x-goog-api-key", `{"models":[{"name":"models/gemini-synthetic"}]}`},
		{"kimi", "/coding/v1/", "/coding/v1/models", "Authorization", `{"data":[{"id":"kimi-for-coding"}]}`},
	} {
		for _, method := range []string{"apikey", ""} {
			t.Run(tc.provider+"/"+method, func(t *testing.T) {
				before := Known()
				var calls atomic.Int32
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					if r.Method != http.MethodGet || r.URL.Path != tc.path {
						t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					}
					want := "synthetic-selected-key"
					if tc.header == "Authorization" {
						want = "Bearer " + want
					}
					if r.Header.Get(tc.header) != want {
						t.Error("incorrect selected credential")
					}
					fmt.Fprint(w, tc.body)
				}))
				defer srv.Close()
				models, supported, err := DiscoverSelectedModels(context.Background(), tc.provider, "synthetic-selected-key", method, srv.URL+tc.basePath)
				if err != nil || !supported || len(models) != 1 || calls.Load() != 1 {
					t.Fatalf("models=%v supported=%v err=%v calls=%d", models, supported, err, calls.Load())
				}
				if models[0].Provider != tc.provider || models[0].Source != "live" {
					t.Fatalf("wrong model identity: %+v", models[0])
				}
				if !reflect.DeepEqual(before, Known()) {
					t.Fatal("discovery changed the installed catalog")
				}
			})
		}
	}
}

func TestDiscoverSelectedModelsUnsupportedIsolation(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		t.Error("unsupported discovery made a request")
	}))
	defer srv.Close()
	for _, id := range []string{"anthropic", "openai", "google", "kimi"} {
		for _, method := range []string{"oauth", "unknown"} {
			models, supported, err := DiscoverSelectedModels(context.Background(), id, "synthetic-oauth", method, srv.URL)
			if models != nil || supported || err != nil {
				t.Fatalf("%s/%s: models=%v supported=%v err=%v", id, method, models, supported, err)
			}
		}
	}
	for _, id := range []string{"", "unknown", "openai-codex", "google-vertex", "deepseek", "amazon-bedrock", "bedrock", "local", "ollama", LlamaCPPProviderID, LMStudioProviderID} {
		models, supported, err := DiscoverSelectedModels(context.Background(), id, "synthetic-key", "apikey", srv.URL)
		if models != nil || supported || err != nil {
			t.Fatalf("%s: models=%v supported=%v err=%v", id, models, supported, err)
		}
	}
	if calls.Load() != 0 {
		t.Fatalf("made %d requests", calls.Load())
	}
}

func TestDiscoverSelectedModelsAdapters(t *testing.T) {
	for _, tc := range []struct {
		id, path, query, body string
		public                bool
	}{
		{"xai", "/v1/models", "", `{"data":[{"id":"grok-synthetic"}]}`, false},
		{"yolo-auto", "/v1/models", "", `{"data":[{"id":"synthetic-chat"}]}`, false},
		{"cheaperinference", "/v1/models", "type=text&streaming=true", `{"data":[{"id":"synthetic-chat","type":"text","endpoint":"/v1/chat/completions","capabilities":{"streaming":true}}]}`, false},
		{"opper", "/v1/models", "view=simplified", `{"data":[{"id":"synthetic-chat","opper":{"type":"llm","capabilities":["tools"]}}]}`, false},
		{"openrouter", "/v1/models", "", `{"data":[{"id":"synthetic-chat"}]}`, true},
		{"gondola", "/v1/models", "", `{"data":[{"id":"synthetic-chat","modality":"text","endpoint":"/v1/chat/completions"}]}`, true},
		{"runcrate", "/v1/models", "", `{"data":[{"id":"synthetic-chat","input_modalities":["text"],"output_modalities":["text"],"supported_features":["tools"]}]}`, true},
		{"cloudgpu", "/v1/models", "", `{"data":[{"id":"synthetic-chat"}]}`, true},
		{"atlascloud", "/v1/models", "", `{"data":[{"id":"synthetic/chat","input_modalities":[{"type":"text"}],"output_modalities":[{"type":"text"}]}]}`, false},
		{"martllm", "/v1/models", "", `{"data":[{"id":"synthetic-chat","input_modalities":["text"],"output_modalities":["text"],"supports_tools":true}]}`, true},
		{"impact-relay", "/v1/models", "", `{"data":[{"id":"synthetic-chat","capabilities":["tools"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}}]}`, true},
		{"trustedrouter", "/v1/models", "", `{"data":[{"id":"synthetic/chat","architecture":{"input_modalities":["text"],"output_modalities":["text"]},"supported_parameters":["tools"],"trustedrouter":{"supports_chat":true}}]}`, true},
	} {
		t.Run(tc.id, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != tc.path || r.URL.RawQuery != tc.query {
					t.Errorf("wrong endpoint: %s", r.URL)
				}
				wantAuth := "Bearer synthetic-key"
				if tc.public {
					wantAuth = ""
				}
				if r.Header.Get("Authorization") != wantAuth {
					t.Error("incorrect authentication")
				}
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			models, supported, err := DiscoverSelectedModels(context.Background(), tc.id, "synthetic-key", "apikey", srv.URL+"/v1")
			if !supported || err != nil || len(models) != 1 || calls.Load() != 1 {
				t.Fatalf("models=%v supported=%v err=%v calls=%d", models, supported, err, calls.Load())
			}
			if models[0].Provider != tc.id {
				t.Fatalf("wrong provider: %s", models[0].Provider)
			}
		})
	}
}

func TestDiscoverSelectedModelsCopilotTokenEndpoint(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/models" || r.Header.Get("Authorization") != "Bearer synthetic-session-token" {
			t.Error("incorrect Copilot endpoint or token")
		}
		fmt.Fprint(w, `{"data":[{"id":"synthetic-chat","model_picker_enabled":true}]}`)
	}))
	defer srv.Close()
	pat := seedCopilotTestToken(t, srv.URL)
	models, supported, err := DiscoverSelectedModels(context.Background(), "github-copilot", pat, "oauth", "http://unused.invalid")
	if !supported || err != nil || len(models) != 1 || calls.Load() != 1 {
		t.Fatalf("models=%v supported=%v err=%v calls=%d", models, supported, err, calls.Load())
	}
}

func TestDiscoverSelectedModelsCustomConfiguration(t *testing.T) {
	customProvidersMu.Lock()
	old := customProviders
	customProviders = map[string]CustomProviderConfig{}
	customProvidersMu.Unlock()
	t.Cleanup(func() {
		customProvidersMu.Lock()
		customProviders = old
		customProvidersMu.Unlock()
	})
	for _, tc := range []struct {
		id, api, path, body string
		noAuth, override    bool
	}{
		{"custom-chat", "openai", "/v1/models", `{"data":[{"id":"company-chat"}]}`, false, false},
		{"custom-responses", APIResponses, "/v1/models", `{"data":[{"id":"company-chat"}]}`, true, true},
		{"custom-google", "google", "/v1/models", `{"models":[{"name":"models/company-chat","supportedGenerationMethods":["generateContent"]}]}`, false, false},
	} {
		t.Run(tc.id, func(t *testing.T) {
			var calls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.URL.Path != tc.path {
					t.Errorf("wrong custom endpoint: %s", r.URL.Path)
				}
				header, want := "Authorization", "Bearer synthetic-key"
				if tc.api == "google" {
					header, want = "x-goog-api-key", "synthetic-key"
				}
				if tc.noAuth {
					want = ""
				}
				if r.Header.Get(header) != want {
					t.Error("incorrect custom authentication")
				}
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			cfg := CustomProviderConfig{BaseURL: srv.URL + "/v1", API: tc.api, NoAuth: tc.noAuth, Discover: true}
			base := ""
			if tc.override {
				base, cfg.BaseURL = cfg.BaseURL, "http://unused.invalid/v1"
			}
			customProvidersMu.Lock()
			customProviders[tc.id] = cfg
			customProviders["disabled-custom"] = CustomProviderConfig{BaseURL: srv.URL}
			customProviders["missing-base"] = CustomProviderConfig{Discover: true}
			customProviders["deepseek"] = cfg
			customProvidersMu.Unlock()
			models, supported, err := DiscoverSelectedModels(context.Background(), tc.id, "synthetic-key", "apikey", base)
			if !supported || err != nil || len(models) != 1 || models[0].Provider != tc.id || calls.Load() != 1 {
				t.Fatalf("models=%v supported=%v err=%v calls=%d", models, supported, err, calls.Load())
			}
			for _, id := range []string{"disabled-custom", "missing-base", "deepseek"} {
				_, supported, err := DiscoverSelectedModels(context.Background(), id, "synthetic-key", "apikey", srv.URL)
				if supported || err != nil || calls.Load() != 1 {
					t.Fatalf("%s should be unsupported: supported=%v err=%v calls=%d", id, supported, err, calls.Load())
				}
			}
		})
	}
}

func TestDiscoverSelectedModelsKimiDefaultEndpoint(t *testing.T) {
	old := http.DefaultTransport
	t.Cleanup(func() { http.DefaultTransport = old })
	calls := 0
	http.DefaultTransport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://api.kimi.com/coding/v1/models" {
			t.Errorf("wrong default Kimi endpoint: %s", r.URL)
		}
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"kimi-for-coding"}]}`)),
			Header:     make(http.Header),
		}, nil
	})
	models, supported, err := DiscoverSelectedModels(context.Background(), "kimi", "synthetic-key", "apikey", "")
	if !supported || err != nil || len(models) != 1 || models[0].Provider != "kimi" || calls != 1 {
		t.Fatalf("models=%v supported=%v err=%v calls=%d", models, supported, err, calls)
	}
}

func TestDiscoverSelectedModelsSupportedFailureAndEmpty(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusForbidden} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(status)
			fmt.Fprint(w, `{"data":[]}`)
		}))
		models, supported, err := DiscoverSelectedModels(context.Background(), "openrouter", "", "", srv.URL)
		srv.Close()
		if !supported || len(models) != 0 || (err != nil) != (status != http.StatusOK) {
			t.Fatalf("status=%d models=%v supported=%v err=%v", status, models, supported, err)
		}
	}
}
