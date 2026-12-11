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

func TestDiscoverImpactRelayMapsChatModels(t *testing.T) {
	const body = `{"object":"list","data":[
		{"id":"glm-5.4","display_name":"GLM 5.4","object":"model","owned_by":"zai","context_length":1000000,"max_output_tokens":128000,
		 "capabilities":["reasoning","tools"],"reasoning_efforts":["minimal","low","high","max","unknown"],
		 "pricing":{"input":0.5,"output":1.6,"cached_input":0.1,"cache_write":0.5,"unit":"usd_per_1m_tokens"},
		 "architecture":{"input_modalities":["text"],"output_modalities":["text"]},
		 "pricing_per_token":{"prompt":"0.0000005","completion":"0.0000016","currency":"USD"}},
		{"id":"kimi-k3.1","display_name":"Kimi K3.1","context_length":262144,"max_output_tokens":16384,
		 "capabilities":["reasoning","vision","tools"],
		 "pricing":{"input":0.6,"output":2.5},
		 "architecture":{"input_modalities":["text","image","audio"],"output_modalities":["text"]}},
		{"id":"no-limits","capabilities":["tools"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}},
		{"id":"glm-5.4","display_name":"Duplicate","capabilities":["tools"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}},
		{"id":"no-tools","capabilities":["reasoning"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}},
		{"id":"image-model","capabilities":["tools"],"architecture":{"input_modalities":["text"],"output_modalities":["image"]}},
		{"id":"speech-to-text","capabilities":["tools"],"architecture":{"input_modalities":["audio"],"output_modalities":["text"]}},
		{"id":"no-architecture","capabilities":["tools"]},
		{"id":"","capabilities":["tools"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "" {
			t.Error("public catalog request carried a credential")
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	models, err := DiscoverImpactRelay(context.Background(), srv.URL+"/v1/")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %+v", models)
	}

	glm := models[0]
	if glm.Provider != "impact-relay" || glm.ID != "glm-5.4" || glm.DisplayName != "GLM 5.4" ||
		glm.ContextWindow != 1000000 || glm.MaxOutput != 128000 || !glm.Reasoning ||
		glm.PriceInput != 0.5 || glm.PriceOutput != 1.6 ||
		glm.BaseURL != srv.URL+"/v1" || glm.Source != "live" || !slices.Equal(glm.Input, []string{"text"}) {
		t.Errorf("glm model = %+v", glm)
	}
	kimi := models[1]
	if kimi.ID != "kimi-k3.1" || kimi.MaxOutput != 16384 || !slices.Equal(kimi.Input, []string{"text", "image"}) {
		t.Errorf("kimi model = %+v", kimi)
	}
	fallback := models[2]
	if fallback.DisplayName != "no-limits" || fallback.ContextWindow != 32768 || fallback.MaxOutput != 4096 || fallback.Reasoning {
		t.Errorf("fallback metadata = %+v", fallback)
	}

	SetLiveModels(models)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewImpactRelay("test-key", srv.URL+"/v1").(*openaiClient)
	if got := AvailableReasoningLevels(glm); !slices.Equal(got, []string{"", "minimum", "low", "high", "max"}) {
		t.Errorf("GLM reasoning levels = %q", got)
	}
	for _, tc := range []struct{ requested, want string }{
		{"max", "max"}, {"medium", "high"}, {"minimum", "minimal"}, {"off", ""},
	} {
		wire, err := client.buildRequest(Request{Model: glm.ID, Reasoning: tc.requested})
		if err != nil {
			t.Fatal(err)
		}
		if wire.ReasoningEffort != tc.want {
			t.Errorf("GLM reasoning %q sent %q, want %q", tc.requested, wire.ReasoningEffort, tc.want)
		}
	}
	wire, err := client.buildRequest(Request{Model: kimi.ID, Reasoning: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.Model != kimi.ID || wire.MaxCompletionTok == nil || *wire.MaxCompletionTok != 16384 || wire.ReasoningEffort != "high" {
		t.Errorf("wire request = %+v", wire)
	}
}

func TestDiscoverImpactRelayCachePricing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		pricing string
		read    float64
		write   float64
	}{
		{"published", `"cached_input":0.1,"cache_write":1.25`, 0.1, 1.25},
		{"missing", `"input":1`, 0, 0},
		{"negative", `"cached_input":-0.1,"cache_write":-1.25`, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, `{"data":[{"id":"model","capabilities":["tools"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]},"pricing":{%s}}]}`, tc.pricing)
			}))
			defer srv.Close()
			models, err := DiscoverImpactRelay(context.Background(), srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			if len(models) != 1 {
				t.Fatalf("models = %+v, want one model", models)
			}
			m := models[0]
			if m.PriceCacheRead != tc.read || m.PriceCacheWrite != tc.write {
				t.Errorf("cache prices = %g/%g, want %g/%g", m.PriceCacheRead, m.PriceCacheWrite, tc.read, tc.write)
			}
			got := ComputeCost(m, Usage{CacheReadTokens: 1000000, CacheWriteTokens: 2000000})
			want := tc.read + 2*tc.write
			if math.Abs(got-want) > 1e-12 {
				t.Errorf("cached token cost = %g, want %g", got, want)
			}
		})
	}
}

func TestDiscoverImpactRelayReplacesSeed(t *testing.T) {
	SetLiveModels([]Model{{
		Provider: "impact-relay", ID: "qwen3.8-27b-free", DisplayName: "Qwen3.8 27B (free)",
		ContextWindow: 524288, MaxOutput: 65536, PriceInput: 0.2, Source: "live",
	}})
	t.Cleanup(func() { SetLiveModels(nil) })
	m, err := FindModel("impact-relay", "qwen3.8-27b-free")
	if err != nil {
		t.Fatal(err)
	}
	if m.ContextWindow != 524288 || m.MaxOutput != 65536 || m.PriceInput != 0.2 {
		t.Errorf("seed metadata was not replaced: %+v", m)
	}
}

func TestDiscoverImpactRelayErrors(t *testing.T) {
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
			if _, err := DiscoverImpactRelay(context.Background(), srv.URL); err == nil {
				t.Fatal("expected discovery error")
			}
		})
	}
}

// Bare Impact Relay IDs such as claude-opus-5-5 also exist in other providers'
// catalogs. Before discovery, requests must not borrow that metadata.
func TestImpactRelayOfflineRequestMetadata(t *testing.T) {
	SetLiveModels(nil)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewImpactRelay("test-key", "https://example.invalid/v1").(*openaiClient)
	for _, id := range []string{"claude-haiku-5-5", "unknown-impact-relay-model"} {
		t.Run(id, func(t *testing.T) {
			wire, err := client.buildRequest(Request{Model: id, Reasoning: "high"})
			if err != nil {
				t.Fatal(err)
			}
			if wire.MaxTokens == nil || *wire.MaxTokens != 4096 {
				t.Errorf("max_tokens = %v, want 4096", wire.MaxTokens)
			}
			if wire.MaxCompletionTok != nil || wire.ReasoningEffort != "" {
				t.Errorf("borrowed reasoning metadata: max_completion_tokens=%v, reasoning_effort=%q", wire.MaxCompletionTok, wire.ReasoningEffort)
			}
		})
	}
}
