package continuous

import (
	"context"
	"encoding/json"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/core"
	"github.com/patriceckhart/zot/packages/provider"
)

func TestHostModelVisionExports(t *testing.T) {
	const name = "host-vision-exports"
	catalog := []provider.Model{
		{Provider: name, ID: "unknown", DisplayName: "Unknown", ContextWindow: 32000, MaxOutput: 4000},
		{Provider: name, ID: "text", DisplayName: "Text", Input: []string{"text"}, ContextWindow: 64000, MaxOutput: 8000, API: provider.APIResponses, BaseURL: "http://localhost:1/v1", PriceInput: 2},
		{Provider: name, ID: "vision", DisplayName: "Vision", Input: []string{"text", "IMAGE"}, ContextWindow: 128000, MaxOutput: 16000, Reasoning: true},
	}
	provider.SetManagedModelsForProvider(name, catalog)
	t.Cleanup(func() { provider.SetManagedModelsForProvider(name, nil) })

	// Exported slices and capability pointers are private to each snapshot.
	models := hostModels(name)
	if len(models) != len(catalog) {
		t.Fatalf("models = %+v", models)
	}
	models[1].Input[0] = "image"
	if models[1].SupportsVision == nil {
		t.Fatal("text model has unknown vision support")
	}
	*models[1].SupportsVision = true
	fresh := hostModels(name)
	if !reflect.DeepEqual(fresh[1].Input, catalog[1].Input) || fresh[1].SupportsVision == nil || *fresh[1].SupportsVision {
		t.Fatalf("export mutation leaked: %+v", fresh[1])
	}
	for _, want := range catalog {
		got, err := provider.FindModel(name, want.ID)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("provider metadata changed: %+v, want %+v, error %v", got, want, err)
		}
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	engine := echoEngine(&scriptedClient{}, core.NewRegistry())
	host, err := NewHost(newTestRuntime(t), engine, HostOptions{})
	if err != nil {
		t.Fatal(err)
	}
	server := &HostServer{Host: host, Engine: engine, DefaultConfig: AgentConfig{Provider: name}}
	a, b := net.Pipe()
	defer a.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		server.ServeConn(ctx, b)
	}()
	t.Cleanup(func() { a.Close(); cancel(); <-done })
	client, err := NewClient(ctx, a, "")
	if err != nil {
		t.Fatal(err)
	}
	check := func(params map[string]any, wantProvider string) {
		t.Helper()
		var response struct {
			Provider string            `json:"provider"`
			Models   []json.RawMessage `json:"models"`
		}
		if err := client.CallInto(ctx, "model.list", params, &response); err != nil {
			t.Fatal(err)
		}
		if response.Provider != wantProvider || len(response.Models) != len(catalog) {
			t.Fatalf("response = %+v", response)
		}
		for i, raw := range response.Models {
			var fields map[string]json.RawMessage
			var got HostModel
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, &got); err != nil {
				t.Fatal(err)
			}
			want := catalog[i]
			if got.Provider != want.Provider || got.ID != want.ID || got.DisplayName != want.DisplayName || got.ContextWindow != want.ContextWindow || got.MaxOutput != want.MaxOutput || got.Reasoning != want.Reasoning || !reflect.DeepEqual(got.Input, want.Input) {
				t.Fatalf("model = %+v, want %+v", got, want)
			}
			if i == 0 {
				if _, ok := fields["input"]; ok {
					t.Fatalf("unknown input emitted: %s", raw)
				}
				if _, ok := fields["supports_vision"]; ok {
					t.Fatalf("unknown vision emitted: %s", raw)
				}
			} else if got.SupportsVision == nil || *got.SupportsVision != (i == 2) {
				t.Fatalf("vision flag = %s", raw)
			}
		}
	}
	check(map[string]any{}, name)
	check(map[string]any{"provider": name}, name)
	check(map[string]any{"available": true}, name) // Legacy fallback.
	server.AvailableModels = func(context.Context) ([]HostModel, error) { return hostModels(name), nil }
	check(map[string]any{"available": true, "provider": "ignored"}, "")
}
