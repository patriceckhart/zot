package provider

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestDiscoverTrustedRouterMapsChatModels(t *testing.T) {
	const body = `{"object":"list","data":[
		{"id":"z-ai/glm-5.3","name":"Z.ai: GLM 5.3","context_length":1048576,
		 "architecture":{"modality":"text+image->text","input_modalities":["text","image"],"output_modalities":["text"]},
		 "pricing":{"prompt":"0.0000001899","completion":"0.000001477","input_cache_read":"0.00000018779"},
		 "top_provider":{"context_length":1048576,"max_completion_tokens":131072},
		 "supported_parameters":["tools","tool_choice","max_tokens","reasoning","reasoning_effort"],
		 "trustedrouter":{"supports_chat":true}},
		{"id":"vendor/no-limits","context_length":null,
		 "architecture":{"input_modalities":["text"],"output_modalities":["text"]},
		 "pricing":{"prompt":"-1","completion":"-1"},"top_provider":{"max_completion_tokens":null},
		 "supported_parameters":["tools"],"trustedrouter":{"supports_chat":true}},
		{"id":"z-ai/glm-5.3","name":"Duplicate","architecture":{"input_modalities":["text"],"output_modalities":["text"]},"supported_parameters":["tools"],"trustedrouter":{"supports_chat":true}},
		{"id":"vendor/no-tools","architecture":{"input_modalities":["text"],"output_modalities":["text"]},"supported_parameters":["max_tokens"],"trustedrouter":{"supports_chat":true}},
		{"id":"vendor/not-chat","architecture":{"input_modalities":["text"],"output_modalities":["text"]},"supported_parameters":["tools"],"trustedrouter":{"supports_chat":false}},
		{"id":"vendor/image-model","architecture":{"input_modalities":["text"],"output_modalities":["image"]},"supported_parameters":["tools"],"trustedrouter":{"supports_chat":true}},
		{"id":"","architecture":{"input_modalities":["text"],"output_modalities":["text"]},"supported_parameters":["tools"],"trustedrouter":{"supports_chat":true}}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("public catalog request carried a credential")
		}
		if r.Header.Get("X-Title") != "zot" || r.Header.Get("HTTP-Referer") != "https://www.zot.sh" {
			t.Errorf("attribution headers = %v", r.Header)
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	models, err := DiscoverTrustedRouter(context.Background(), srv.URL+"/v1/")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %+v", models)
	}

	near := func(got, want float64) bool { return math.Abs(got-want) < 1e-9 }
	glm := models[0]
	if glm.Provider != "trustedrouter" || glm.ID != "z-ai/glm-5.3" || glm.DisplayName != "Z.ai: GLM 5.3" ||
		glm.ContextWindow != 1048576 || glm.MaxOutput != 131072 || !glm.Reasoning ||
		!near(glm.PriceInput, 0.1899) || !near(glm.PriceOutput, 1.477) || !near(glm.PriceCacheRead, 0.18779) ||
		glm.BaseURL != srv.URL+"/v1" || glm.Source != "live" || !slices.Equal(glm.Input, []string{"text", "image"}) {
		t.Errorf("glm model = %+v", glm)
	}
	fallback := models[1]
	if fallback.DisplayName != "vendor/no-limits" || fallback.ContextWindow != 32768 || fallback.MaxOutput != 4096 ||
		fallback.Reasoning || fallback.PriceInput != 0 || fallback.PriceOutput != 0 || !slices.Equal(fallback.Input, []string{"text"}) {
		t.Errorf("fallback metadata = %+v", fallback)
	}

	SetLiveModels(models)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewTrustedRouter("test-key", srv.URL+"/v1").(*openaiClient)
	wire, err := client.buildRequest(Request{Model: glm.ID, Reasoning: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.Model != glm.ID || wire.MaxCompletionTok == nil || *wire.MaxCompletionTok != 131072 || wire.ReasoningEffort != "high" {
		t.Errorf("wire request = %+v", wire)
	}
}

func TestTrustedRouterRequestAttribution(t *testing.T) {
	req, err := http.NewRequest(http.MethodPost, trustedrouterDefaultBaseURL+"/chat/completions", nil)
	if err != nil {
		t.Fatal(err)
	}
	NewTrustedRouter("test-key", "").(*openaiClient).setAttributionHeaders(req)
	if req.Header.Get("X-Title") != "zot" || req.Header.Get("HTTP-Referer") != "https://www.zot.sh" {
		t.Errorf("attribution headers = %v", req.Header)
	}
	if req.Header.Get("X-OpenRouter-Title") != "" || req.Header.Get("X-OpenRouter-Categories") != "" {
		t.Errorf("OpenRouter-only headers sent: %v", req.Header)
	}
}

func TestTrustedRouterUnknownModelRequest(t *testing.T) {
	client := NewTrustedRouter("test-key", "").(*openaiClient)
	// deepseek-ai/deepseek-v4-flash is another gateway's seed entry. Its
	// metadata must not be borrowed.
	for _, id := range []string{"deepseek-ai/deepseek-v4-flash", "vendor/new-model"} {
		wire, err := client.buildRequest(Request{Model: id})
		if err != nil {
			t.Fatal(err)
		}
		if wire.Model != id || wire.MaxTokens == nil || *wire.MaxTokens != 4096 || wire.MaxCompletionTok != nil {
			t.Errorf("unexpected fallback request: %+v", wire)
		}
	}
}

func TestDiscoverTrustedRouterReplacesSeed(t *testing.T) {
	SetLiveModels([]Model{{
		Provider: "trustedrouter", ID: "deepseek/deepseek-v4-flash", DisplayName: "DeepSeek V4 Flash",
		ContextWindow: 524288, MaxOutput: 65536, PriceInput: 0.2, Source: "live",
	}})
	t.Cleanup(func() { SetLiveModels(nil) })
	m, err := FindModel("trustedrouter", "deepseek/deepseek-v4-flash")
	if err != nil {
		t.Fatal(err)
	}
	if m.ContextWindow != 524288 || m.MaxOutput != 65536 || m.PriceInput != 0.2 {
		t.Errorf("seed metadata was not replaced: %+v", m)
	}
}

func TestDiscoverTrustedRouterErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"unavailable", http.StatusServiceUnavailable, "unavailable"},
		{"invalid-json", http.StatusOK, "not json"},
		{"missing-data", http.StatusOK, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			if _, err := DiscoverTrustedRouter(context.Background(), srv.URL); err == nil {
				t.Fatal("expected discovery error")
			}
		})
	}
}
