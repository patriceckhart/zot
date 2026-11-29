package agent

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/continuous"
	"github.com/patriceckhart/zot/packages/provider"
)

func TestContinuousCatalogRefreshModelEndpointOverride(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	const name = "refresh-model-endpoint"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "" {
			t.Error("unexpected discovery connection")
		}
		fmt.Fprint(w, `{"data":[{"id":"overridden"}]}`)
	}))
	defer server.Close()
	continuousRefreshProviders(t, map[string]provider.UserProvider{name: {BaseURL: server.URL + "/v1", Auth: "none", Discover: true, Models: []provider.UserModel{{ID: "overridden", BaseURL: "http://127.0.0.1:1/v1", ContextWindow: 50000}}}})
	host := Resolved{Provider: "openai", Model: "gpt-4o-mini", Credential: "synthetic-host"}
	catalog := newContinuousCatalog(host, io.Discard)
	host.continuousCatalog = catalog
	config := continuous.AgentConfig{Provider: name, Model: "overridden"}
	for _, switching := range []bool{true, false, false} {
		resolved, err := catalog.inference(context.Background(), host, config, switching)
		if err != nil {
			t.Fatal(err)
		}
		if resolved.BaseURL != "http://127.0.0.1:1/v1" || resolved.Credential != "" {
			t.Fatal("provider default replaced model-specific endpoint")
		}
	}
}

func TestCopilotBackgroundRefreshPreservesSparseMetadata(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	const id = "copilot-sparse-background"
	provider.SetManagedModelsForProvider("github-copilot", []provider.Model{{Provider: "github-copilot", ID: id, Input: []string{"text", "image"}, ContextWindow: 54321, MaxOutput: 2345, API: provider.APIResponses}})
	original := http.DefaultTransport
	http.DefaultTransport = continuousCatalogTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Host + r.URL.Path {
		case "api.github.com/copilot_internal/v2/token":
			body = fmt.Sprintf(`{"token":"synthetic-session","expires_at":%d}`, time.Now().Add(time.Hour).Unix())
		case "api.individual.githubcopilot.com/models":
			body = `{"data":[{"id":"copilot-sparse-background","model_picker_enabled":true}]}`
		default:
			return nil, fmt.Errorf("unexpected synthetic request")
		}
		return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	defer func() { http.DefaultTransport = original }()
	if err := refreshCopilotModels(context.Background(), "synthetic-background"); err != nil {
		t.Fatal(err)
	}
	model := continuousRefreshModel(t, "github-copilot", id)
	if model.SupportsVision() == nil || !*model.SupportsVision() || model.ContextWindow != 54321 || model.MaxOutput != 2345 || model.API != provider.APIResponses {
		t.Fatal("background refresh discarded known metadata")
	}
}
