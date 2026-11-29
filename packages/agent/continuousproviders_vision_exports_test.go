package agent

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"

	"github.com/patriceckhart/zot/packages/provider"
)

func TestContinuousAvailableModelsVisionExports(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	const name = "available-vision-exports"
	catalog := []provider.Model{
		{Provider: name, ID: "unknown", DisplayName: "Unknown", ContextWindow: 32000, MaxOutput: 4000},
		{Provider: name, ID: "text", DisplayName: "Text", Input: []string{"text"}, ContextWindow: 64000, MaxOutput: 8000, API: provider.APIResponses, BaseURL: "http://localhost:1/v1", PriceInput: 2},
		{Provider: name, ID: "vision", DisplayName: "Vision", Input: []string{"text", "image"}, ContextWindow: 128000, MaxOutput: 16000, Reasoning: true},
	}
	provider.SetManagedModelsForProvider(name, catalog)
	t.Cleanup(func() { provider.SetManagedModelsForProvider(name, nil) })
	// Exclude every other catalog provider so this test never checks credentials.
	var disabled []string
	for _, model := range provider.Active() {
		if model.Provider != name {
			disabled = append(disabled, model.Provider)
		}
	}
	if err := SaveConfig(Config{DisabledProviders: disabled}); err != nil {
		t.Fatal(err)
	}
	host := Resolved{Provider: name, Model: "text"}
	models, err := continuousAvailableModels(context.Background(), host)
	if err != nil || len(models) != len(catalog) {
		t.Fatalf("models = %+v, error %v", models, err)
	}
	for i, got := range models {
		want := catalog[i]
		if got.Provider != want.Provider || got.ID != want.ID || got.DisplayName != want.DisplayName || got.ContextWindow != want.ContextWindow || got.MaxOutput != want.MaxOutput || got.Reasoning != want.Reasoning || !reflect.DeepEqual(got.Input, want.Input) {
			t.Fatalf("model = %+v, want %+v", got, want)
		}
		raw, err := json.Marshal(got)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if got.SupportsVision != nil {
				t.Fatal("unknown model reports vision support")
			}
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
	models[1].Input[0] = "image"
	*models[1].SupportsVision = true
	fresh, err := continuousAvailableModels(context.Background(), host)
	if err != nil || !reflect.DeepEqual(fresh[1].Input, catalog[1].Input) || fresh[1].SupportsVision == nil || *fresh[1].SupportsVision {
		t.Fatalf("export mutation leaked: %+v, error %v", fresh, err)
	}
	for _, want := range catalog {
		got, err := provider.FindModel(name, want.ID)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("provider routing/limits changed: %+v, want %+v, error %v", got, want, err)
		}
	}
	if err := SaveConfig(Config{DisabledProviders: append(disabled, name)}); err != nil {
		t.Fatal(err)
	}
	if got, err := continuousAvailableModels(context.Background(), host); err != nil || len(got) != 0 {
		t.Fatalf("disabled host models = %+v, error %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := continuousAvailableModels(ctx, host); err != context.Canceled {
		t.Fatalf("cancellation = %v", err)
	}
}
