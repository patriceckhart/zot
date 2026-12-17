package modes

import (
	"context"
	"errors"
	"testing"

	"github.com/patriceckhart/zot/packages/core"
	"github.com/patriceckhart/zot/packages/provider"
)

func TestCopyLastResponse(t *testing.T) {
	t.Setenv("SSH_CONNECTION", "")
	t.Setenv("SSH_TTY", "")
	const markdown = "  Original indent\n\n```go\n\tindented()\n```\n"
	a := core.NewAgent(nil, "", "", nil)
	a.SetMessages([]provider.Message{
		{Role: provider.RoleAssistant, Content: []provider.Content{provider.TextBlock{Text: "old"}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{provider.ReasoningBlock{Summary: "not copied"}, provider.TextBlock{Text: markdown}}},
		{Role: provider.RoleAssistant, Content: []provider.Content{provider.ToolCallBlock{ID: "call"}}},
		{Role: provider.RoleTool, Content: []provider.Content{provider.TextBlock{Text: "tool output"}}},
	})
	i := &Interactive{agent: a}
	ctx := context.Background()
	var copied string
	i.copyLastResponse(ctx, func(_ context.Context, text string) error {
		copied = text
		return nil
	}, nil)
	if copied != markdown || i.statusErr != "" || i.statusOK == "" {
		t.Fatalf("copy = %q, status = %q / %q", copied, i.statusOK, i.statusErr)
	}
	i.copyLastResponse(ctx, func(_ context.Context, _ string) error {
		return errors.New("clipboard unavailable")
	}, nil)
	if i.statusOK != "" || i.statusErr != "/copy: clipboard unavailable" {
		t.Fatalf("unexpected failure status = %q / %q", i.statusOK, i.statusErr)
	}
	for _, env := range []string{"SSH_CONNECTION", "SSH_TTY"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv(env, "synthetic")
			i.copyLastResponse(ctx, nil, func(_ context.Context, text string) error {
				if text != markdown {
					t.Fatalf("terminal got %q", text)
				}
				return nil
			})
			if i.statusOK != "terminal clipboard request sent" || i.statusErr != "" {
				t.Fatalf("unexpected SSH status = %q / %q", i.statusOK, i.statusErr)
			}
		})
	}
	a.SetMessages(nil)
	i.copyLastResponse(ctx, func(_ context.Context, _ string) error {
		t.Fatal("clipboard should not be called for an empty transcript")
		return nil
	}, nil)
	if i.statusOK != "" || i.statusErr != "/copy: no assistant response to copy" {
		t.Fatalf("unexpected empty status = %q / %q", i.statusOK, i.statusErr)
	}
}
