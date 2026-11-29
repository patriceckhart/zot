package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/continuous"
	"github.com/patriceckhart/zot/packages/provider"
)

type continuousCatalogTransport func(*http.Request) (*http.Response, error)

func (f continuousCatalogTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestContinuousServeFirstCatalogIncludesCopilotVision(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	t.Setenv("COPILOT_GITHUB_TOKEN", "synthetic-"+t.Name())
	t.Setenv("GITHUB_COPILOT_TOKEN", "")
	provider.SetModelAvailability("github-copilot", nil)
	provider.SetManagedModelsForProvider("github-copilot", nil)
	t.Cleanup(func() {
		provider.SetModelAvailability("github-copilot", nil)
		provider.SetManagedModelsForProvider("github-copilot", nil)
		provider.SetLiveModels(nil)
		provider.SetUserModels(nil)
	})
	var discoveryRequests atomic.Int32
	originalTransport := http.DefaultTransport
	http.DefaultTransport = continuousCatalogTransport(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.URL.Host + r.URL.Path {
		case "api.github.com/copilot_internal/v2/token":
			body = fmt.Sprintf(`{"token":"synthetic-session","expires_at":%d}`, time.Now().Add(time.Hour).Unix())
		case "api.individual.githubcopilot.com/models":
			discoveryRequests.Add(1)
			body = `{"data":[
			 {"id":"gpt-6.1-sol","model_picker_enabled":true,"capabilities":{"supports":{"vision":true}}},
			 {"id":"text-only","model_picker_enabled":true,"capabilities":{"supports":{"vision":false}}},
			 {"id":"unknown","model_picker_enabled":true}
			]}`
		default:
			return nil, fmt.Errorf("unexpected network request to %s", r.URL.Host)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	dir, err := os.MkdirTemp("", "zcv")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "h.sock")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	served := make(chan error, 1)
	store := filepath.Join(t.TempDir(), "store")
	go func() {
		served <- runContinuousServe(ctx, []string{"--store", store, "--durability", "process", "--socket", sock, "--provider", "github-copilot", "--model", "gpt-6.1-sol", "--no-ext", "--no-mcp", "--no-skills"}, io.Discard)
	}()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("serve shutdown: %v", err)
		}
	})
	var client *continuous.Client
	for {
		conn, dialErr := continuous.DialLocal(ctx, sock)
		if dialErr == nil {
			client, err = continuous.NewClient(ctx, conn, "")
			if err != nil {
				conn.Close()
				t.Fatal(err)
			}
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("continuous listener did not start")
		case <-time.After(10 * time.Millisecond):
		}
	}
	defer client.Close()
	if discoveryRequests.Load() != 1 {
		t.Fatalf("catalog published before discovery: requests=%d", discoveryRequests.Load())
	}
	for _, params := range []map[string]any{{"provider": "github-copilot"}, {"available": true}} {
		var got struct {
			Models []map[string]json.RawMessage `json:"models"`
		}
		if err := client.CallInto(ctx, "model.list", params, &got); err != nil {
			t.Fatal(err)
		}
		copilotCount := 0
		for _, row := range got.Models {
			if string(row["provider"]) != `"github-copilot"` {
				if params["provider"] != nil {
					t.Fatalf("provider-scoped list returned %s", row["provider"])
				}
				continue
			}
			copilotCount++
			var id string
			json.Unmarshal(row["id"], &id)
			switch id {
			case "gpt-6.1-sol":
				if string(row["supports_vision"]) != "true" || string(row["input"]) != `["text","image"]` || string(row["context_window"]) != "1050000" {
					t.Fatalf("vision metadata/curated limits lost: %s", row)
				}
			case "text-only":
				if string(row["supports_vision"]) != "false" || string(row["input"]) != `["text"]` {
					t.Fatalf("text metadata lost: %s", row)
				}
			case "unknown":
				if row["supports_vision"] != nil || row["input"] != nil {
					t.Fatalf("unknown vision was guessed: %s", row)
				}
			default:
				t.Fatalf("unexpected model %s", id)
			}
		}
		if copilotCount != 3 {
			t.Fatalf("got %d Copilot models, want 3", copilotCount)
		}
	}
	if _, err := os.Stat(ModelCachePath()); !os.IsNotExist(err) {
		t.Fatal("account-specific discovery persisted to shared cache")
	}
}

func TestContinuousServeLoadsUserCapabilitiesBeforeResolve(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	const name = "continuous-vision-fixture"
	body := `{"providers":{"continuous-vision-fixture":{"baseUrl":"http://127.0.0.1:1/v1","auth":"none","models":[{"id":"vision-model","input":["text","image"],"contextWindow":12345}]}}}`
	if err := os.WriteFile(UserModelsPath(), []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		os.Remove(UserModelsPath())
		loadRuntimeCatalog()
		provider.SetLiveModels(nil)
	})
	// Cancellation prevents opening a listener, but only after the custom
	// provider has been loaded and successfully resolved by startup.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runContinuousServe(ctx, []string{"--store", filepath.Join(t.TempDir(), "store"), "--provider", name, "--model", "vision-model", "--no-ext"}, io.Discard)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("custom model was not resolved before cancellation: %v", err)
	}
	model, err := provider.FindModel(name, "vision-model")
	if err != nil || model.SupportsVision() == nil || !*model.SupportsVision() || model.ContextWindow != 12345 {
		t.Fatalf("user capability metadata missing: %+v, %v", model, err)
	}
}

func TestContinuousCapabilityDiscoveryFailureAndCancellation(t *testing.T) {
	t.Setenv("ZOT_HOME", t.TempDir())
	provider.SetModelAvailability("github-copilot", nil)
	provider.SetManagedModelsForProvider("github-copilot", []provider.Model{{Provider: "github-copilot", ID: "existing", Input: []string{"text", "image"}}})
	t.Cleanup(func() {
		provider.SetModelAvailability("github-copilot", nil)
		provider.SetManagedModelsForProvider("github-copilot", nil)
	})
	originalTransport := http.DefaultTransport
	http.DefaultTransport = continuousCatalogTransport(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: 503, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("sensitive-vendor-body")), Request: r}, nil
	})
	t.Cleanup(func() { http.DefaultTransport = originalTransport })
	var diagnostics bytes.Buffer
	host := Resolved{Provider: "github-copilot", Credential: "synthetic-" + t.Name()}
	if err := prepareContinuousModelCapabilities(context.Background(), host, &diagnostics); err != nil {
		t.Fatalf("optional discovery failed host: %v", err)
	}
	if !strings.Contains(diagnostics.String(), "discovery failed") || strings.Contains(diagnostics.String(), "sensitive-vendor-body") {
		t.Fatalf("unsafe or absent diagnostics: %q", diagnostics.String())
	}
	model, err := provider.FindModel("github-copilot", "existing")
	if err != nil || model.SupportsVision() == nil || !*model.SupportsVision() {
		t.Fatal("discovery failure discarded existing capabilities")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := prepareContinuousModelCapabilities(ctx, host, io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation ignored: %v", err)
	}
}
