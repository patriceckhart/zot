package modes

import (
	"context"
	"strings"

	"github.com/patriceckhart/zot/packages/provider"
	"github.com/patriceckhart/zot/packages/tui"
)

func latestAssistantResponse(messages []provider.Message) string {
	for n := len(messages) - 1; n >= 0; n-- {
		if messages[n].Role == provider.RoleAssistant {
			if text := assistantText(messages[n]); strings.TrimSpace(text) != "" {
				return text
			}
		}
	}
	return ""
}

func (i *Interactive) copyLastResponse(ctx context.Context, local, terminal func(context.Context, string) error) {
	i.mu.Lock()
	agent := i.agent
	i.mu.Unlock()

	var text, notice, failure string
	if agent != nil {
		text = latestAssistantResponse(agent.Messages())
	}
	switch {
	case text == "":
		failure = "/copy: no assistant response to copy"
	default:
		write := local
		notice = "assistant response copied to clipboard"
		if tui.IsSSHSession() {
			write = terminal
			notice = "terminal clipboard request sent"
		}
		err := write(ctx, text)
		if err != nil {
			failure = "/copy: " + err.Error()
			notice = ""
		}
	}
	i.mu.Lock()
	i.statusOK, i.statusErr = notice, failure
	i.mu.Unlock()
	i.invalidate()
}
