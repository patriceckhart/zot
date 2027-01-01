package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

const quicksilverproTestModels = `{"data":[
	{"id":"glm-5.4","context_length":1048576,"supported_apis":["chat.completions","responses"],"architecture":{"input_modalities":["text","image"],"output_modalities":["text"]}},
	{"id":"qwen3.7-flash","context_length":1000000,"supported_apis":["chat.completions"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}},
	{"id":"unlisted","supported_apis":["chat.completions"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}},
	{"id":"glm-5.4","supported_apis":["chat.completions"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}},
	{"id":"image-chat","supported_apis":["chat.completions"],"architecture":{"input_modalities":["text"],"output_modalities":["text","image"]}},
	{"id":"image-only","supported_apis":["images.generations"],"architecture":{"input_modalities":["text"],"output_modalities":["image"]}},
	{"id":"transcriber","supported_apis":["audio.transcriptions"],"architecture":{"input_modalities":["audio"],"output_modalities":["text"]}},
	{"id":"","supported_apis":["chat.completions"],"architecture":{"input_modalities":["text"],"output_modalities":["text"]}}
]}`

// quicksilverproTestServer serves the keyed model list and the public feed.
func quicksilverproTestServer(t *testing.T, feedStatus int, feed string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer test-key" {
				t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
			fmt.Fprint(w, quicksilverproTestModels)
		case "/pricing.json":
			if r.Header.Get("Authorization") != "" {
				t.Error("the key was sent to the public feed")
			}
			w.WriteHeader(feedStatus)
			fmt.Fprint(w, feed)
		default:
			t.Errorf("request path = %q", r.URL.Path)
		}
	}))
	t.Cleanup(srv.Close)
	original := quicksilverproCatalogueURL
	quicksilverproCatalogueURL = srv.URL + "/pricing.json"
	t.Cleanup(func() { quicksilverproCatalogueURL = original })
	return srv.URL + "/v1"
}

func TestDiscoverQuickSilverProMapsChatModels(t *testing.T) {
	baseURL := quicksilverproTestServer(t, http.StatusOK, `{"models":[
		{"id":"glm-5.4","name":"GLM 5.4","capabilities":["tools","reasoning"],"max_output_tokens":131072,"input_per_1m":1.54,"output_per_1m":4.84,"cached_input_per_1m":0.286,"cache_write_per_1m":1.9},
		{"id":"qwen3.7-flash","name":"Qwen3.7 Flash","capabilities":["tools"],"max_output_tokens":null,"input_per_1m":0.024,"output_per_1m":0.104}
	]}`)
	models, supported, err := DiscoverSelectedModels(context.Background(), "quicksilverpro", "test-key", "apikey", baseURL+"/")
	if err != nil || !supported {
		t.Fatalf("supported = %v, err = %v", supported, err)
	}
	if len(models) != 3 {
		t.Fatalf("models = %+v", models)
	}
	glm := models[0]
	if glm.Provider != "quicksilverpro" || glm.ID != "glm-5.4" || glm.DisplayName != "GLM 5.4" ||
		glm.ContextWindow != 1048576 || glm.MaxOutput != 131072 || !glm.Reasoning ||
		glm.PriceInput != 1.54 || glm.PriceOutput != 4.84 || glm.PriceCacheRead != 0.286 || glm.PriceCacheWrite != 1.9 ||
		glm.BaseURL != baseURL || glm.Source != "live" || !slices.Equal(glm.Input, []string{"text", "image"}) {
		t.Errorf("glm model = %+v", glm)
	}
	qwen := models[1]
	if qwen.ContextWindow != 1000000 || qwen.MaxOutput != 8192 || qwen.Reasoning || !slices.Equal(qwen.Input, []string{"text"}) {
		t.Errorf("qwen model = %+v", qwen)
	}
	unlisted := models[2]
	if unlisted.DisplayName != "unlisted" || unlisted.ContextWindow != 32768 || unlisted.MaxOutput != 8192 || unlisted.Reasoning {
		t.Errorf("unlisted model = %+v", unlisted)
	}

	SetLiveModels(models)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewQuickSilverPro("test-key", baseURL).(*openaiClient)
	wire, err := client.buildRequest(Request{Model: glm.ID, Reasoning: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.Model != glm.ID || wire.MaxCompletionTok == nil || *wire.MaxCompletionTok != 131072 || wire.ReasoningEffort != "high" {
		t.Errorf("wire request = %+v", wire)
	}
}

func TestDiscoverQuickSilverProWithoutFeed(t *testing.T) {
	baseURL := quicksilverproTestServer(t, http.StatusServiceUnavailable, `{}`)
	models, err := DiscoverQuickSilverPro(context.Background(), "test-key", baseURL)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 || models[0].DisplayName != "glm-5.4" || models[0].ContextWindow != 1048576 ||
		models[0].MaxOutput != 8192 || models[0].Reasoning || models[0].PriceInput != 0 {
		t.Errorf("models = %+v", models)
	}
}

func TestQuickSilverProUnknownModelRequest(t *testing.T) {
	SetLiveModels(nil)
	client := NewQuickSilverPro("test-key", "").(*openaiClient)
	// gpt-5.4-mini is in other providers' catalogs; its metadata is not used.
	for _, id := range []string{"gpt-5.4-mini", "unlisted-model"} {
		wire, err := client.buildRequest(Request{Model: id, Reasoning: "high"})
		if err != nil {
			t.Fatal(err)
		}
		if wire.MaxTokens == nil || *wire.MaxTokens != 4096 || wire.MaxCompletionTok != nil || wire.ReasoningEffort != "" {
			t.Errorf("%s: unexpected fallback request: %+v", id, wire)
		}
	}
}

func TestDiscoverQuickSilverProErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"unauthorized": {http.StatusUnauthorized, `{"error":"invalid key"}`},
		"invalid json": {http.StatusOK, `not json`},
		"missing data": {http.StatusOK, `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			if models, err := DiscoverQuickSilverPro(context.Background(), "bad-key", srv.URL+"/v1"); err == nil {
				t.Errorf("models = %+v, want error", models)
			}
		})
	}
}
