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

func TestDiscoverScrokroadMapsModels(t *testing.T) {
	const body = `{"object":"list","data":[
		{"id":"deepseek-v4.1-flash-uncensored","display_name":"DeepSeek V4.1 Flash 1214 Uncensored","context_length":1048576,
		 "architecture":{"input_modalities":["text","image"],"output_modalities":["text"]},
		 "supported_parameters":["max_tokens","max_completion_tokens","tools","tool_choice","reasoning_effort"],
		 "pricing":{"prompt":"0.00000025","completion":"0.00000092","input_cache_read":"0.000000039"},
		 "scrokroad":{"max_output_tokens":131072,"supports_tools":true}},
		{"id":"small-output","context_length":65536,
		 "architecture":{"input_modalities":["text"],"output_modalities":["text"]},
		 "supported_parameters":["tools"],
		 "pricing":{"prompt":"0.000001","completion":"0.000002","input_cache_read":null},
		 "scrokroad":{"max_output_tokens":8192,"supports_tools":true}},
		{"id":"no-limits","pricing":null,"scrokroad":{"supports_tools":true}},
		{"id":"no-tools","context_length":65536,"scrokroad":{"max_output_tokens":8192,"supports_tools":false}},
		{"id":"small-output","display_name":"Duplicate","scrokroad":{"supports_tools":true}},
		{"id":"","scrokroad":{"supports_tools":true}}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	models, err := DiscoverScrokroad(context.Background(), "test-key", srv.URL+"/v1/")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %+v", models)
	}
	near := func(got, want float64) bool { return math.Abs(got-want) < 1e-9 }
	flash := models[0]
	if flash.Provider != "scrokroad" || flash.DisplayName != "DeepSeek V4.1 Flash 1214 Uncensored" ||
		flash.ContextWindow != 1048576 || flash.MaxOutput != 32768 || !flash.Reasoning ||
		!near(flash.PriceInput, 0.25) || !near(flash.PriceOutput, 0.92) || !near(flash.PriceCacheRead, 0.039) ||
		!slices.Equal(flash.Input, []string{"text", "image"}) || flash.BaseURL != srv.URL+"/v1" || flash.Source != "live" {
		t.Errorf("flash = %+v", flash)
	}
	small := models[1]
	if small.DisplayName != "small-output" || small.MaxOutput != 8192 || small.Reasoning || small.PriceCacheRead != 0 ||
		!slices.Equal(small.Input, []string{"text"}) {
		t.Errorf("small = %+v", small)
	}
	fallback := models[2]
	if fallback.ContextWindow != 32768 || fallback.MaxOutput != 4096 || fallback.PriceInput != 0 {
		t.Errorf("fallback = %+v", fallback)
	}

	SetLiveModels(models)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewScrokroad("test-key", srv.URL+"/v1").(*openaiClient)
	wire, err := client.buildRequest(Request{Model: flash.ID, Reasoning: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.Model != flash.ID || wire.MaxCompletionTok == nil || *wire.MaxCompletionTok != 32768 || wire.ReasoningEffort != "high" {
		t.Errorf("wire request = %+v", wire)
	}
}

// Before discovery, a bare ID shared with another provider must not borrow
// that provider's limits or reasoning fields.
func TestScrokroadOfflineRequestMetadata(t *testing.T) {
	SetLiveModels(nil)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewScrokroad("test-key", "https://example.invalid/v1").(*openaiClient)
	wire, err := client.buildRequest(Request{Model: "claude-haiku-5-5", Reasoning: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.MaxTokens == nil || *wire.MaxTokens != 4096 || wire.MaxCompletionTok != nil || wire.ReasoningEffort != "" {
		t.Errorf("unexpected fallback request: %+v", wire)
	}
}

func TestDiscoverScrokroadErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"unauthorized", http.StatusUnauthorized, `{"error":{"code":"invalid_api_key"}}`},
		{"invalid-json", http.StatusOK, "not json"},
		{"missing-data", http.StatusOK, `{}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			if _, err := DiscoverScrokroad(context.Background(), "bad-key", srv.URL+"/v1"); err == nil {
				t.Fatal("expected discovery error")
			}
		})
	}
}
