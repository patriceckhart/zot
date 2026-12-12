package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestDiscoverAtlaraMapsChatModels(t *testing.T) {
	const models = `{"object":"list","data":[
		{"id":"DeepSeek-V4.1-Flash","display_name":"DeepSeek-V4.1-Flash","object":"model"},
		{"id":"qwen/qwen3.8-27b","display_name":"qwen/qwen3.8-27b","object":"model"},
		{"id":"vendor/unlisted","object":"model"},
		{"id":"DeepSeek-V4.1-Flash","display_name":"Duplicate","object":"model"},
		{"id":"gemini-embedding-2","object":"model"},
		{"id":"black-forest-labs/flux.2-klein-4b","object":"model"},
		{"id":"openai/gpt-image-2","object":"model"},
		{"id":"whisper-1","object":"model"},
		{"id":"gpt-4o-mini-transcribe","object":"model"},
		{"id":"old-model","object":"model"},
		{"id":"","object":"model"}
	]}`
	const catalogue = `{"object":"list","data":[
		{"model_id":"DeepSeek-V4.1-Flash","capabilities":["chat","vision","tool_use","reasoning"],"context_window":1000000,"price_in":0.1575,"price_out":0.4725},
		{"model_id":"qwen/qwen3.8-27b","capabilities":["chat","tool_use"],"context_window":262144,"price_in":0.3,"price_out":1.2},
		{"model_id":"old-model","capabilities":["chat"],"context_window":8192,"deprecated":true}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer test-key" {
				t.Errorf("authorization = %q", r.Header.Get("Authorization"))
			}
			fmt.Fprint(w, models)
		case "/v1/model-catalogue":
			fmt.Fprint(w, catalogue)
		default:
			t.Errorf("request path = %q", r.URL.Path)
		}
	}))
	defer srv.Close()

	got, err := DiscoverAtlara(context.Background(), "test-key", srv.URL+"/v1/")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	if !slices.Equal(ids, []string{"DeepSeek-V4.1-Flash", "qwen/qwen3.8-27b", "vendor/unlisted"}) {
		t.Fatalf("ids = %v", ids)
	}
	flash := got[0]
	if flash.Provider != "atlara" || flash.ContextWindow != 1000000 || flash.MaxOutput != 8192 || !flash.Reasoning ||
		flash.PriceInput != 0.1575 || flash.PriceOutput != 0.4725 || !slices.Equal(flash.Input, []string{"text", "image"}) ||
		flash.BaseURL != srv.URL+"/v1" || flash.Source != "live" {
		t.Errorf("flash = %+v", flash)
	}
	qwen := got[1]
	if qwen.ContextWindow != 262144 || qwen.Reasoning || !slices.Equal(qwen.Input, []string{"text"}) {
		t.Errorf("qwen = %+v", qwen)
	}
	fallback := got[2]
	if fallback.DisplayName != "vendor/unlisted" || fallback.ContextWindow != 32768 || fallback.MaxOutput != 4096 || fallback.PriceInput != 0 {
		t.Errorf("fallback = %+v", fallback)
	}

	SetLiveModels(got)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewAtlara("test-key", srv.URL+"/v1").(*openaiClient)
	wire, err := client.buildRequest(Request{Model: qwen.ID})
	if err != nil {
		t.Fatal(err)
	}
	if wire.Model != qwen.ID || wire.MaxTokens == nil || *wire.MaxTokens != 8192 {
		t.Errorf("wire request = %+v", wire)
	}
}

func TestDiscoverAtlaraWithoutCatalogue(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/model-catalogue" {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"data":[{"id":"GLM-5.3"},{"id":"gemini-embedding-2"}]}`)
	}))
	defer srv.Close()
	got, err := DiscoverAtlara(context.Background(), "test-key", srv.URL+"/v1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != "GLM-5.3" || got[0].ContextWindow != 32768 || got[0].MaxOutput != 4096 {
		t.Fatalf("models = %+v", got)
	}
}

// Atlara is not in the shared adapter table: discovery makes a second,
// unauthenticated request for the public catalogue.
func TestDiscoverSelectedModelsAtlara(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("Authorization") != "Bearer synthetic-key" {
				t.Error("incorrect authentication")
			}
			fmt.Fprint(w, `{"data":[{"id":"synthetic-chat"}]}`)
		case "/v1/model-catalogue":
			if r.Header.Get("Authorization") != "" {
				t.Error("catalogue request carried the key")
			}
			fmt.Fprint(w, `{"data":[]}`)
		default:
			t.Errorf("wrong endpoint: %s", r.URL)
		}
	}))
	defer srv.Close()
	models, supported, err := DiscoverSelectedModels(context.Background(), "atlara", "synthetic-key", "apikey", srv.URL+"/v1")
	if !supported || err != nil || len(models) != 1 || models[0].Provider != "atlara" {
		t.Fatalf("models=%v supported=%v err=%v", models, supported, err)
	}
}

func TestAtlaraUnknownModelRequest(t *testing.T) {
	client := NewAtlara("test-key", "").(*openaiClient)
	wire, err := client.buildRequest(Request{Model: "gpt-5.5"})
	if err != nil {
		t.Fatal(err)
	}
	// A bare ID shared with another provider must not borrow its metadata.
	if wire.MaxTokens == nil || *wire.MaxTokens != 4096 || wire.MaxCompletionTok != nil {
		t.Fatalf("unexpected fallback request: %+v", wire)
	}
}

func TestDiscoverAtlaraErrors(t *testing.T) {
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
			if models, err := DiscoverAtlara(context.Background(), "bad-key", srv.URL+"/v1"); err == nil {
				t.Errorf("models = %+v, want error", models)
			}
		})
	}
}
