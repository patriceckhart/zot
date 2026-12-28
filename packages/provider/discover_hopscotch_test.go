package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDiscoverHopscotchMapsChatModels(t *testing.T) {
	const models = `{"object":"list","data":[
		{"id":"z-ai/glm-5.3","object":"model","owned_by":"Zhipu AI","uniblock":{"display_name":"GLM-5.3","context_window_tokens":1000000,"max_output_tokens":128000,"endpoint_families":["chat_completions"],"modalities_in":["text"],"capabilities":{"vision":"no"},"deprecated_at":null}},
		{"id":"anthropic/claude-sonnet-5-5","object":"model","uniblock":{"display_name":"Claude Sonnet 5.5","context_window_tokens":1000000,"max_output_tokens":128000,"endpoint_families":["chat_completions"],"modalities_in":["text","image","pdf"],"capabilities":{"vision":"yes"}}},
		{"id":"moonshot-kimi/kimi-k3.1-pro","object":"model","uniblock":{"display_name":"Kimi K3.1 Pro","context_window_tokens":null,"max_output_tokens":null,"endpoint_families":["chat_completions"],"capabilities":{"vision":"unknown"}}},
		{"id":"vendor/future-retirement","object":"model","uniblock":{"context_window_tokens":8192,"max_output_tokens":65536,"endpoint_families":["chat_completions"],"deprecated_at":4102444800000}},
		{"id":"z-ai/glm-5.3","object":"model","uniblock":{"display_name":"Duplicate","endpoint_families":["chat_completions"]}},
		{"id":"vendor/retired","object":"model","uniblock":{"endpoint_families":["chat_completions"],"deprecated_at":1000}},
		{"id":"vendor/text-embedding","object":"model","uniblock":{"endpoint_families":["embeddings"]}},
		{"id":"vendor/image-model","object":"model","uniblock":{"endpoint_families":["image_generations"]}},
		{"id":"vendor/responses-only","object":"model","uniblock":{"endpoint_families":["responses"]}},
		{"id":"bare-id","object":"model","uniblock":{"endpoint_families":["chat_completions"]}},
		{"id":"","object":"model"}
	]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			t.Errorf("request path = %q", r.URL.Path)
		}
		if r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("authorization = %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, models)
	}))
	defer srv.Close()

	got, err := DiscoverHopscotch(context.Background(), "test-key", srv.URL+"/v1/")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 0, len(got))
	for _, m := range got {
		ids = append(ids, m.ID)
	}
	want := []string{"z-ai/glm-5.3", "anthropic/claude-sonnet-5-5", "moonshot-kimi/kimi-k3.1-pro", "vendor/future-retirement"}
	if !slices.Equal(ids, want) {
		t.Fatalf("ids = %v, want %v", ids, want)
	}
	glm := got[0]
	if glm.Provider != "hopscotch" || glm.DisplayName != "GLM-5.3" || glm.ContextWindow != 1000000 || glm.MaxOutput != 128000 ||
		glm.Reasoning || glm.PriceInput != 0 || !slices.Equal(glm.Input, []string{"text"}) || glm.BaseURL != srv.URL+"/v1" || glm.Source != "live" {
		t.Errorf("glm = %+v", glm)
	}
	if claude := got[1]; !slices.Equal(claude.Input, []string{"text", "image"}) {
		t.Errorf("claude input = %v", claude.Input)
	}
	if kimi := got[2]; kimi.ContextWindow != 32768 || kimi.MaxOutput != 4096 {
		t.Errorf("kimi fallback limits = %d/%d", kimi.ContextWindow, kimi.MaxOutput)
	}
	if capped := got[3]; capped.MaxOutput != 4096 {
		t.Errorf("output above the window = %d, want 4096", capped.MaxOutput)
	}
}

func TestDiscoverHopscotchErrors(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		body   string
	}{
		"unauthorized": {http.StatusUnauthorized, `{"error":{"type":"authentication_error"}}`},
		"invalid json": {http.StatusOK, `not json`},
		"missing data": {http.StatusOK, `{}`},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			if models, err := DiscoverHopscotch(context.Background(), "bad-key", srv.URL+"/v1"); err == nil {
				t.Errorf("models = %+v, want error", models)
			}
		})
	}
}

func TestDiscoverSelectedModelsHopscotch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-key" {
			t.Errorf("request = %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		fmt.Fprint(w, `{"data":[{"id":"synthetic/chat","uniblock":{"endpoint_families":["chat_completions"]}}]}`)
	}))
	defer srv.Close()
	models, supported, err := DiscoverSelectedModels(context.Background(), "hopscotch", "synthetic-key", "apikey", srv.URL+"/v1")
	if !supported || err != nil || len(models) != 1 || models[0].Provider != "hopscotch" {
		t.Fatalf("models=%v supported=%v err=%v", models, supported, err)
	}
}

// Requests for unknown routed IDs keep conservative limits instead of
// borrowing another provider's metadata, and never send reasoning fields.
func TestHopscotchRequestSerialization(t *testing.T) {
	SetLiveModels(nil)
	t.Cleanup(func() { SetLiveModels(nil) })
	client := NewHopscotch("test-key", "").(*openaiClient)
	if client.baseURL != "https://api.hopscotchlabs.ai/v1" {
		t.Errorf("base URL = %q", client.baseURL)
	}
	for id, wantMax := range map[string]int{"z-ai/glm-5.3": 128000, "openai-main/gpt-5.5": 4096} {
		wire, err := client.buildRequest(Request{Model: id, Reasoning: "medium"})
		if err != nil {
			t.Fatal(err)
		}
		if wire.Model != id || wire.MaxTokens == nil || *wire.MaxTokens != wantMax || wire.MaxCompletionTok != nil || wire.ReasoningEffort != "" || wire.Temperature != nil {
			t.Errorf("%s wire request = %+v", id, wire)
		}
	}
}

func TestHopscotchStreamsTextAndToolCalls(t *testing.T) {
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-key" {
			t.Errorf("request = %s %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		w.Header().Set("content-type", "text/event-stream")
		for _, chunk := range []string{
			`{"choices":[{"index":0,"delta":{"role":"assistant","content":"Checking"}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read","arguments":"{\"path\":"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"go.mod\"}"}}]}}]}`,
			`{"choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":5}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", chunk)
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	client := NewHopscotch("test-key", srv.URL+"/v1")
	events, err := client.Stream(context.Background(), Request{
		Model:    "z-ai/glm-5.3",
		Messages: []Message{{Role: RoleUser, Content: []Content{TextBlock{Text: "read go.mod"}}}},
		Tools:    []Tool{{Name: "read", Description: "Read a file", Schema: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}},"required":["path"]}`)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	var done EventDone
	for event := range events {
		switch v := event.(type) {
		case EventTextDelta:
			text.WriteString(v.Delta)
		case EventDone:
			done = v
		}
	}
	if done.Err != nil || done.Stop != StopToolUse || text.String() != "Checking" {
		t.Fatalf("done = %+v, text = %q", done, text.String())
	}
	var call *ToolCallBlock
	for _, c := range done.Message.Content {
		if v, ok := c.(ToolCallBlock); ok {
			call = &v
		}
	}
	if call == nil || call.ID != "call_1" || call.Name != "read" || string(call.Arguments) != `{"path":"go.mod"}` {
		t.Fatalf("tool call = %+v", call)
	}
	if body["model"] != "z-ai/glm-5.3" || body["stream"] != true || body["max_tokens"] == nil || body["max_completion_tokens"] != nil || body["reasoning_effort"] != nil {
		t.Errorf("request body = %v", body)
	}
	if tools, _ := body["tools"].([]any); len(tools) != 1 {
		t.Errorf("tools = %v", body["tools"])
	}
}

func TestHopscotchReportsAPIErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"model id must be provider/model","type":"invalid_request_error","code":"model_id_not_pinned"}}`)
	}))
	defer srv.Close()
	events, err := NewHopscotch("test-key", srv.URL+"/v1").Stream(context.Background(), Request{
		Model:    "glm-5.3",
		Messages: []Message{{Role: RoleUser, Content: []Content{TextBlock{Text: "hi"}}}},
	})
	// Setup failures are returned directly; later ones arrive on EventDone.
	if err == nil {
		for event := range events {
			if v, ok := event.(EventDone); ok {
				err = v.Err
			}
		}
	}
	if err == nil || !strings.Contains(err.Error(), "http 400") || !strings.Contains(err.Error(), "model_id_not_pinned") {
		t.Fatalf("error = %v", err)
	}
}

func TestHopscotchStreamCancellation(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"index":0,"delta":{"content":"partial"}}]}`+"\n\n")
		w.(http.Flusher).Flush()
		close(started)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	defer srv.Close()
	defer close(release)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := NewHopscotch("test-key", srv.URL+"/v1").Stream(ctx, Request{
		Model:    "z-ai/glm-5.3",
		Messages: []Message{{Role: RoleUser, Content: []Content{TextBlock{Text: "hi"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	cancel()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case event, ok := <-events:
			if !ok {
				t.Fatal("stream closed without EventDone")
			}
			if done, isDone := event.(EventDone); isDone {
				if done.Err == nil && done.Stop != StopAborted {
					t.Fatalf("done after cancel = %+v", done)
				}
				return
			}
		case <-deadline:
			t.Fatal("stream did not stop after cancellation")
		}
	}
}
