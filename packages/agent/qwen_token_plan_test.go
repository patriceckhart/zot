package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/provider"
	"github.com/patriceckhart/zot/packages/provider/auth"
)

func TestQwenTokenPlanFallbackDoesNotUseEndpointOverride(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasSuffix(name, "_API_KEY") || strings.HasPrefix(name, "AWS_") {
			t.Setenv(name, "")
		}
	}
	for _, name := range []string{"ANTHROPIC_OAUTH_TOKEN", "HF_TOKEN", "COPILOT_GITHUB_TOKEN", "GITHUB_COPILOT_TOKEN", "GOOGLE_APPLICATION_CREDENTIALS"} {
		t.Setenv(name, "")
	}
	if err := SetKimiCLIFallbackDisabled(true); err != nil {
		t.Fatal(err)
	}
	if err := AuthStoreFor().SetAPIKey(provider.QwenTokenPlanID, "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	args := Args{NoSkill: true}
	if r, err := Resolve(args, true); err != nil || r.Provider != provider.QwenTokenPlanID {
		t.Fatalf("expected Qwen fallback without an override, got %q, %v", r.Provider, err)
	}
	args.BaseURL = "https://override.example.invalid/v1"
	if r, err := Resolve(args, true); err == nil {
		t.Fatalf("expected credential error with an unbound endpoint override, got provider %q", r.Provider)
	}
	args.Provider = provider.QwenTokenPlanID
	if r, err := Resolve(args, true); err != nil || r.BaseURL != args.BaseURL || r.Credential != "synthetic-key" {
		t.Fatalf("expected the explicit Qwen provider and endpoint to work, got %v", err)
	}
}

func TestQwenTokenPlan(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("QWEN_TOKEN_PLAN_API_KEY", "")
	t.Setenv("QWEN_TOKEN_PLAN_TEAM_API_KEY", "")
	t.Setenv("DASHSCOPE_API_KEY", "synthetic-pay-as-you-go")
	args := Args{Provider: provider.QwenTokenPlanID, NoSkill: true}
	if _, err := Resolve(args, true); err == nil || !strings.Contains(err.Error(), "set QWEN_TOKEN_PLAN_TEAM_API_KEY") {
		t.Fatalf("expected a Token Plan credential error, got %v", err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	manager := auth.NewManager(AuthStoreFor())
	t.Cleanup(manager.Close)
	if err := manager.LoginAPIKey(ctx, provider.QwenTokenPlanID, "synthetic-plan-key"); err != nil {
		t.Fatal(err)
	}
	resolved, err := Resolve(args, true)
	if err != nil {
		t.Fatal(err)
	}
	if resolved.Model != provider.QwenTokenPlanDefaultModel || resolved.Credential != "synthetic-plan-key" {
		t.Fatal("expected the default model and stored Token Plan credential")
	}

	t.Setenv("QWEN_TOKEN_PLAN_API_KEY", "synthetic-env-key")
	requests := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/compatible-mode/v1/chat/completions" {
			t.Error("expected a Chat Completions POST")
		}
		if r.Header.Get("Authorization") != "Bearer synthetic-env-key" {
			t.Error("expected the Token Plan environment credential")
		}
		var body struct {
			Model           string `json:"model"`
			EnableThinking  *bool  `json:"enable_thinking"`
			MaxTokens       int    `json:"max_tokens"`
			ReasoningEffort string `json:"reasoning_effort"`
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		if err != nil || body.Model != provider.QwenTokenPlanDefaultModel || body.EnableThinking == nil || !*body.EnableThinking || body.MaxTokens != 128 || body.ReasoningEffort != "xhigh" {
			t.Errorf("unexpected Qwen request: %+v, %v", body, err)
		}
		select {
		case requests <- struct{}{}:
		default:
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: [DONE]\n\n"))
	}))
	t.Cleanup(srv.Close)
	args.BaseURL = srv.URL + "/compatible-mode/v1"
	resolved, err = Resolve(args, true)
	if err != nil {
		t.Fatal(err)
	}
	events, err := resolved.NewClient().Stream(ctx, provider.Request{
		Model: resolved.Model, Reasoning: "xhigh", MaxTokens: 128,
		Messages: []provider.Message{{Role: provider.RoleUser, Content: []provider.Content{provider.TextBlock{Text: "hello"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range events {
	}
	select {
	case <-requests:
	default:
		t.Fatal("mock gateway did not receive a request")
	}
}
