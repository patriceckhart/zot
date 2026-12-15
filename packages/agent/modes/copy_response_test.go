package modes

import (
	"context"
	"errors"
	"testing"

	"github.com/patriceckhart/zot/packages/core"
	"github.com/patriceckhart/zot/packages/provider"
)

func TestCopyLastResponse(t *testing.T) {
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
	})
	if copied != markdown || i.statusErr != "" || i.statusOK == "" {
		t.Fatalf("copy = %q, status = %q / %q", copied, i.statusOK, i.statusErr)
	}
	i.copyLastResponse(ctx, func(_ context.Context, _ string) error {
		return errors.New("clipboard unavailable")
	})
	if i.statusOK != "" || i.statusErr != "/copy: clipboard unavailable" {
		t.Fatalf("unexpected failure status = %q / %q", i.statusOK, i.statusErr)
	}
	a.SetMessages(nil)
	i.copyLastResponse(ctx, func(_ context.Context, _ string) error {
		t.Fatal("clipboard should not be called for an empty transcript")
		return nil
	})
	if i.statusOK != "" || i.statusErr != "/copy: no assistant response to copy" {
		t.Fatalf("unexpected empty status = %q / %q", i.statusOK, i.statusErr)
	}
}
