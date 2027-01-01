package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestDiscoverAIAPINetworkMapsToolModels(t *testing.T) {
	const body = `{"object":"list","data":[
		{"id":"synthetic-chat","name":"Synthetic Chat","type":"text","context_length":1000000,"max_output_tokens":128000,"features":["tools","reasoning","vision"],
		 "price_usd":{"input_per_1m":0.5,"cached_input_per_1m":0.05,"cache_write_per_1m":0.625,"output_per_1m":2},
		 "long_prompt_prices":[{"above_tokens":100000,"price_usd":{"input_per_1m":1,"cached_input_per_1m":0.1,"cache_write_per_1m":1.25,"output_per_1m":4}}]},
		{"id":"no-limits","type":"text","features":["tools"]},
		{"id":"no-tools","type":"text","features":["reasoning"]},
		{"id":"picture","type":"image"},
		{"id":"vectors","type":"embeddings"},
		{"id":"","type":"text","features":["tools"]}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("request = %s, authorization = %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	models, err := DiscoverAIAPINetwork(context.Background(), "test-key", srv.URL+"/v1/")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 2 {
		t.Fatalf("models = %+v", models)
	}
	chat := models[0]
	if chat.Provider != "aiapi-network" || chat.ID != "synthetic-chat" || chat.DisplayName != "Synthetic Chat" ||
		chat.ContextWindow != 1000000 || chat.MaxOutput != 128000 || !chat.Reasoning ||
		chat.PriceInput != 0.5 || chat.PriceOutput != 2 || chat.PriceCacheRead != 0.05 || chat.PriceCacheWrite != 0.625 ||
		chat.PriceTierInputTokens != 100000 || chat.PriceInputAbove != 1 || chat.PriceOutputAbove != 4 ||
		chat.PriceCacheReadAbove != 0.1 || chat.PriceCacheWriteAbove != 1.25 ||
		chat.BaseURL != srv.URL+"/v1" || chat.Source != "live" || !slices.Equal(chat.Input, []string{"text", "image"}) {
		t.Errorf("chat model = %+v", chat)
	}
	fallback := models[1]
	if fallback.DisplayName != "no-limits" || fallback.ContextWindow != 32768 || fallback.MaxOutput != 4096 ||
		fallback.Reasoning || !slices.Equal(fallback.Input, []string{"text"}) {
		t.Errorf("fallback metadata = %+v", fallback)
	}

	SetLiveModels(models)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewAIAPINetwork("test-key", srv.URL+"/v1").(*openaiClient)
	wire, err := client.buildRequest(Request{Model: chat.ID, Reasoning: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.Model != chat.ID || wire.MaxCompletionTok == nil || *wire.MaxCompletionTok != 128000 || wire.ReasoningEffort != "high" {
		t.Errorf("wire request = %+v", wire)
	}
}

func TestAIAPINetworkUnknownModelRequest(t *testing.T) {
	client := NewAIAPINetwork("test-key", "").(*openaiClient)
	// A bare ID shared with another provider must not borrow its metadata.
	wire, err := client.buildRequest(Request{Model: "gpt-5.5"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.MaxTokens == nil || *wire.MaxTokens != 4096 || wire.MaxCompletionTok != nil {
		t.Fatalf("unexpected fallback request: %+v", wire)
	}
}

func TestDiscoverAIAPINetworkErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"unauthorized": {http.StatusUnauthorized, `{"error":{"code":"invalid_api_key"}}`},
		"invalid json": {http.StatusOK, `not json`},
		"missing data": {http.StatusOK, `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			if models, err := DiscoverAIAPINetwork(context.Background(), "bad-key", srv.URL+"/v1"); err == nil {
				t.Errorf("models = %+v, want error", models)
			}
		})
	}
}
