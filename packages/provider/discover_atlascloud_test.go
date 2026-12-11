package provider

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestDiscoverAtlasCloudMapsChatModels(t *testing.T) {
	const body = `{"data":[
		{"id":"zai-org/glm-5.2","name":"GLM 5.2",
		 "input_modalities":[{"type":"text","supported_inputs":{"max_context_length":{"value":200000,"unit":"token"}},"pricing":[{"type":"prompt","unit":"token","cost_usd":"0.0000005"},{"type":"cached_prompt","unit":"token","cost_usd":"0.0000001"},{"type":"cache_write","unit":"token","cost_usd":"0.000000625"}]}],
		 "output_modalities":[{"type":"text","supported_parameters":{"tools":{"type":"boolean"},"reasoning":{"type":"boolean"}},"max_length":{"value":131072,"unit":"token"},"pricing":[{"type":"completion","unit":"token","cost_usd":"0.0000022"}]}]},
		{"id":"moonshotai/kimi-k2.6","name":"Kimi K2.6",
		 "input_modalities":[{"type":"text","supported_inputs":{"max_context_length":{"value":262144}}},{"type":"image"}],
		 "output_modalities":[{"type":"text","max_length":{"value":16384}}]},
		{"id":"vendor/no-limits","input_modalities":[{"type":"text"}],"output_modalities":[{"type":"text"}]},
		{"id":"zai-org/glm-5.2","name":"Duplicate","input_modalities":[{"type":"text"}],"output_modalities":[{"type":"text"}]},
		{"id":"openai/gpt-image-2","input_modalities":[{"type":"text"}],"output_modalities":[{"type":"text"}]},
		{"id":"vendor/speech","input_modalities":[{"type":"audio"}],"output_modalities":[{"type":"text"}]},
		{"id":"vendor/speech","input_modalities":[{"type":"text"}],"output_modalities":[{"type":"text"}]},
		{"id":"vendor/audio-only","input_modalities":[{"type":"audio"}],"output_modalities":[{"type":"text"}]},
		{"id":"vendor/video","input_modalities":[{"type":"text"}],"output_modalities":[{"type":"video"}]},
		{"id":"","input_modalities":[{"type":"text"}],"output_modalities":[{"type":"text"}]}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, body)
	}))
	defer srv.Close()

	models, err := DiscoverAtlasCloud(context.Background(), "test-key", srv.URL+"/v1/")
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 4 || models[3].ID != "vendor/speech" {
		t.Fatalf("models = %+v", models)
	}
	glm := models[0]
	if glm.Provider != "atlascloud" || glm.ID != "zai-org/glm-5.2" || glm.DisplayName != "GLM 5.2" ||
		glm.ContextWindow != 200000 || glm.MaxOutput != 131072 || !glm.Reasoning ||
		glm.PriceInput != 0.5 || glm.PriceOutput != 2.2 || glm.PriceCacheRead != 0.1 || glm.PriceCacheWrite != 0.625 ||
		glm.BaseURL != srv.URL+"/v1" || glm.Source != "live" || !slices.Equal(glm.Input, []string{"text"}) {
		t.Errorf("glm model = %+v", glm)
	}
	kimi := models[1]
	if kimi.ID != "moonshotai/kimi-k2.6" || kimi.MaxOutput != 16384 || !slices.Equal(kimi.Input, []string{"text", "image"}) || kimi.Reasoning {
		t.Errorf("kimi model = %+v", kimi)
	}
	fallback := models[2]
	if fallback.DisplayName != "vendor/no-limits" || fallback.ContextWindow != 32768 || fallback.MaxOutput != 4096 {
		t.Errorf("fallback metadata = %+v", fallback)
	}

	SetLiveModels(models)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewAtlasCloud("test-key", srv.URL+"/v1").(*openaiClient)
	wire, err := client.buildRequest(Request{Model: glm.ID, Reasoning: "high"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.Model != glm.ID || wire.MaxCompletionTok == nil || *wire.MaxCompletionTok != 131072 || wire.ReasoningEffort != "high" {
		t.Errorf("wire request = %+v", wire)
	}
}

func TestAtlasCloudUnknownModelRequest(t *testing.T) {
	client := NewAtlasCloud("test-key", "").(*openaiClient)
	wire, err := client.buildRequest(Request{Model: "vendor/unlisted-model"})
	if err != nil {
		t.Fatal(err)
	}
	if wire.MaxTokens == nil || *wire.MaxTokens != 4096 || wire.MaxCompletionTok != nil {
		t.Fatalf("unexpected fallback request: %+v", wire)
	}
}

func TestDiscoverAtlasCloudErrors(t *testing.T) {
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
			if models, err := DiscoverAtlasCloud(context.Background(), "bad-key", srv.URL+"/v1"); err == nil {
				t.Errorf("models = %+v, want error", models)
			}
		})
	}
}
