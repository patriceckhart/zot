package modes

import (
	"context"
	"strings"
	"testing"

	"github.com/patriceckhart/zot/packages/core"
	"github.com/patriceckhart/zot/packages/provider"
	"github.com/patriceckhart/zot/packages/tui"
)

func TestFastCommand(t *testing.T) {
	ag := core.NewAgent(nil, "gpt-6.2-sol", "", nil)
	ag.Reasoning = "xhigh"
	i := NewInteractive(InteractiveConfig{Agent: ag, Provider: "openai-codex", Model: ag.Model})
	for _, step := range []struct {
		command string
		want    provider.ServiceTier
		bad     bool
	}{
		{"/fast ultrafast", provider.ServiceTierUltrafast, false},
		{"/fast typo", provider.ServiceTierUltrafast, true},
		{"/fast off", provider.ServiceTierAuto, false},
		{"/fast on", provider.ServiceTierPriority, false},
	} {
		i.runSlash(context.Background(), step.command)
		if got := ag.ServiceTier(); got != step.want {
			t.Errorf("%s: tier = %q, want %q", step.command, got, step.want)
		}
		if (i.statusErr != "") != step.bad {
			t.Errorf("%s: unexpected status error %q", step.command, i.statusErr)
		}
		if ag.Reasoning != "xhigh" {
			t.Errorf("%s: changed reasoning to %q", step.command, ag.Reasoning)
		}
	}
	i.applyModelSelection("openai-codex", "gpt-6.2-astra")
	if ag.Model != "gpt-6.2-astra" || ag.ServiceTier() != provider.ServiceTierAuto {
		t.Errorf("model switch: model = %q, tier = %q, status error = %q", ag.Model, ag.ServiceTier(), i.statusErr)
	}
}

func TestFastPicker(t *testing.T) {
	ctx := context.Background()
	ag := core.NewAgent(nil, "gpt-6.2-sol", "", nil)
	ag.SetServiceTier(provider.ServiceTierPriority)
	i := NewInteractive(InteractiveConfig{Agent: ag, Provider: "openai-codex", Model: ag.Model})
	i.runSlash(ctx, "/fast")
	if !i.settingsDialog.Active() || i.settingsDialog.optionCursor != 1 || ag.ServiceTier() != provider.ServiceTierPriority {
		t.Fatal("picker did not open on Fast without changing the tier")
	}
	i.handleKey(ctx, tui.Key{Kind: tui.KeyDown})
	i.handleKey(ctx, tui.Key{Kind: tui.KeyEsc})
	if i.settingsDialog.Active() || ag.ServiceTier() != provider.ServiceTierPriority {
		t.Fatal("Escape did not close the picker without changing the tier")
	}
	i.runSlash(ctx, "/fast")
	i.handleKey(ctx, tui.Key{Kind: tui.KeyDown})
	i.handleKey(ctx, tui.Key{Kind: tui.KeyEnter})
	if i.settingsDialog.Active() || ag.ServiceTier() != provider.ServiceTierUltrafast {
		t.Fatal("Enter did not apply Ultrafast and close the picker")
	}
}

func TestFastCommandRejectsUnsupportedRoute(t *testing.T) {
	ag := core.NewAgent(nil, "gpt-4o", "", nil)
	i := NewInteractive(InteractiveConfig{Agent: ag, Provider: "openai", Model: ag.Model})
	i.runSlash(context.Background(), "/fast on")
	if ag.ServiceTier() != provider.ServiceTierAuto || !strings.Contains(i.statusErr, "unavailable") {
		t.Errorf("unsupported route: tier = %q, status error = %q", ag.ServiceTier(), i.statusErr)
	}
}
