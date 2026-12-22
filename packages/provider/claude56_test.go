package provider

import (
	"slices"
	"testing"
)

func TestClaude56AdaptiveThinking(t *testing.T) {
	client := NewAnthropic("synthetic-key", "").(*anthropicClient)
	for _, id := range []string{"claude-opus-5-6", "claude-sonnet-5-6"} {
		t.Run(id, func(t *testing.T) {
			model, err := FindModel("anthropic", id)
			if err != nil {
				t.Fatal(err)
			}
			if model.ContextWindow != 1000000 || model.MaxOutput != 128000 || !model.AdaptiveThinking {
				t.Fatalf("unexpected model capabilities: %+v", model)
			}
			levels := []string{"low", "medium", "high", "xhigh", "max"}
			got := AvailableReasoningLevels(model)
			if !slices.Equal(got, levels) {
				t.Fatalf("reasoning levels = %q, want %q", got, levels)
			}
			for _, level := range append(levels, "", "off", "minimum") {
				want := level
				switch level {
				case "", "off", "minimum":
					want = "low"
				}
				temperature := float32(0.5)
				wire, err := client.buildRequest(Request{Model: id, Reasoning: level, Temperature: &temperature})
				if err != nil {
					t.Fatal(err)
				}
				if wire.Model != id || wire.MaxTokens != 128000 || wire.Temperature != nil {
					t.Fatalf("unexpected request: %+v", wire)
				}
				if wire.Thinking == nil || wire.Thinking.Type != "adaptive" || wire.Thinking.BudgetTokens != 0 {
					t.Fatalf("reasoning %q: thinking = %+v, want adaptive without a budget", level, wire.Thinking)
				}
				if wire.OutputConfig == nil || wire.OutputConfig.Effort != want {
					t.Fatalf("reasoning %q: output config = %+v, want effort %q", level, wire.OutputConfig, want)
				}
			}
		})
	}
}
