package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/patriceckhart/zot/packages/continuous"
	"github.com/patriceckhart/zot/packages/provider"
	"github.com/patriceckhart/zot/packages/provider/auth"
)

// Catalog and auth registries have process-global overlays with no exact
// snapshot/restore API. Run each regression in a child of this test binary so
// even pre-existing managed/user entries and availability restrictions survive
// unchanged in the parent. No test reads the developer's home or credentials.
func continuousRefreshIsolated(t *testing.T) bool {
	t.Helper()
	if os.Getenv("ZOT_CONTINUOUS_REFRESH_TEST") == t.Name() {
		return false
	}
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^"+regexp.QuoteMeta(t.Name())+"$", "-test.count=1")
	cmd.Env = append(os.Environ(), "ZOT_CONTINUOUS_REFRESH_TEST="+t.Name(), "ZOT_HOME="+home, "HOME="+home, "USERPROFILE="+home)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("isolated regression: %v\n%s", err, output)
	}
	return true
}

func continuousRefreshJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func continuousRefreshProviders(t *testing.T, providers map[string]provider.UserProvider) {
	t.Helper()
	continuousRefreshJSON(t, UserModelsPath(), provider.UserModelsFile{Providers: providers})
	LoadUserModels()
	registerCustomAPIKeyProviders()
}

func continuousRefreshModel(t *testing.T, name, id string) provider.Model {
	t.Helper()
	m, err := provider.FindModel(name, id)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestContinuousCatalogRefreshStartupOpenAI(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	cached := provider.Model{Provider: "openai", ID: "gpt-refresh-cached", Input: []string{"text", "image"}, ContextWindow: 76543, MaxOutput: 4321, API: provider.APIResponses, PriceInput: 1.5, Source: "cache"}
	provider.SetLiveModels([]provider.Model{cached})
	// A new user entry avoids relying on curated input metadata.
	continuousRefreshProviders(t, map[string]provider.UserProvider{"openai": {Models: []provider.UserModel{{ID: "gpt-refresh-user", Input: []string{"text"}, ContextWindow: 23456, MaxTokens: 1234}}}})
	user := continuousRefreshModel(t, "openai", "gpt-refresh-user")
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-startup-key" {
			t.Error("incorrect selected discovery endpoint or credential")
		}
		fmt.Fprint(w, `{"data":[{"id":"gpt-refresh-cached"},{"id":"gpt-refresh-new"},{"id":"gpt-refresh-user"}]}`)
	}))
	defer server.Close()
	host := Resolved{Provider: "openai", Model: cached.ID, Credential: "synthetic-startup-key", AuthMethod: "apikey", BaseURL: server.URL}
	var diagnostics bytes.Buffer
	if err := prepareContinuousModelCapabilities(context.Background(), host, &diagnostics); err != nil {
		t.Fatal(err)
	}
	got := continuousRefreshModel(t, "openai", cached.ID)
	if strings.Join(got.Input, ",") != "text,image" || got.ContextWindow != cached.ContextWindow || got.MaxOutput != cached.MaxOutput || got.API != cached.API || got.PriceInput != cached.PriceInput || got.Source != "live" || got.Speculative {
		t.Fatalf("ID-only discovery replaced cached metadata: %+v", got)
	}
	unknown := continuousRefreshModel(t, "openai", "gpt-refresh-new")
	if len(unknown.Input) != 0 || unknown.SupportsVision() != nil || unknown.ContextWindow != 0 || unknown.MaxOutput != 0 {
		t.Fatalf("new ID acquired guessed capabilities/limits: %+v", unknown)
	}
	got = continuousRefreshModel(t, "openai", user.ID)
	if strings.Join(got.Input, ",") != strings.Join(user.Input, ",") || got.ContextWindow != user.ContextWindow || got.MaxOutput != user.MaxOutput || got.Source != "user" {
		t.Fatalf("discovery overwrote user metadata: %+v", got)
	}
	if requests.Load() != 1 || diagnostics.Len() != 0 {
		t.Fatalf("startup queries=%d diagnostics=%q", requests.Load(), diagnostics.String())
	}
	if _, err := os.Stat(ModelCachePath()); !os.IsNotExist(err) {
		t.Fatal("selected account discovery wrote the shared cache")
	}
}

func TestContinuousCatalogRefreshServeUncachedSavedSelection(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	continuousRefreshServeUncachedSelection(t, false)
}

func TestContinuousCatalogRefreshServeUncachedExplicitSelection(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	continuousRefreshServeUncachedSelection(t, true)
}

func continuousRefreshServeUncachedSelection(t *testing.T, explicit bool) {
	t.Helper()
	const requested = "gpt-refresh-new"
	t.Setenv("OPENAI_API_KEY", "synthetic-serve-key")
	if _, err := provider.FindModel("openai", requested); err == nil {
		t.Fatal("requested model was already cached")
	}
	saved := requested
	if explicit {
		saved = "gpt-4o-mini"
	}
	// Keep noncanonical whitespace and an unknown field: selection repair or
	// an otherwise innocent config rewrite must not change a single byte.
	config := []byte(fmt.Sprintf("{\n  \"provider\": \"openai\", \"model\": %q,\n  \"theme\": \"dark\", \"refresh_fixture\": true\n}\n", saved))
	if err := os.WriteFile(ConfigPath(), config, 0600); err != nil {
		t.Fatal(err)
	}
	var discovery, inference atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			inference.Add(1)
			http.Error(w, "inference forbidden", http.StatusBadRequest)
			return
		}
		discovery.Add(1)
		if r.Header.Get("Authorization") != "Bearer synthetic-serve-key" {
			t.Error("startup discovery lost its credential")
		}
		fmt.Fprint(w, `{"data":[{"id":"gpt-refresh-new"}]}`)
	}))
	defer server.Close()
	// Short paths also work on Unix platforms with small socket path limits.
	dir, err := os.MkdirTemp("", "zcr")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	sock := filepath.Join(dir, "h.sock")
	args := []string{"--store", filepath.Join(t.TempDir(), "store"), "--durability", "process", "--socket", sock, "--base-url", server.URL, "--cwd", t.TempDir(), "--no-ext", "--no-mcp", "--no-tools", "--no-skills", "--no-context-files"}
	if explicit {
		args = append(args, "--provider", "openai", "--model", requested)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	served := make(chan error, 1)
	go func() { served <- runContinuousServe(ctx, args, io.Discard) }()
	defer func() {
		cancel()
		if err := <-served; err != nil && !errors.Is(err, context.Canceled) {
			t.Errorf("serve shutdown: %v", err)
		}
	}()
	var client *continuous.Client
	for {
		conn, err := continuous.DialLocal(ctx, sock)
		if err == nil {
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
	for _, params := range []map[string]any{{}, {"available": true}} {
		var got struct {
			Models []continuous.HostModel `json:"models"`
		}
		if err := client.CallInto(ctx, "model.list", params, &got); err != nil {
			t.Fatal(err)
		}
		found := false
		for _, m := range got.Models {
			if m.Provider == "openai" && m.ID == requested {
				found = true
				if len(m.Input) != 0 || m.SupportsVision != nil || m.ContextWindow != 0 || m.MaxOutput != 0 {
					t.Fatalf("uncached model acquired guessed metadata: %+v", m)
				}
			}
		}
		if !found {
			t.Fatal("first model.list omitted newly discovered selection")
		}
	}
	var root continuous.Conversation
	if err := client.CallInto(ctx, "conversation.create", map[string]any{"workspace": t.TempDir()}, &root); err != nil {
		t.Fatal(err)
	}
	if root.Config.Provider != "openai" || root.Config.Model != requested {
		t.Fatalf("startup replaced requested selection: %+v", root.Config)
	}
	got, err := os.ReadFile(ConfigPath())
	if err != nil || !bytes.Equal(got, config) {
		t.Fatalf("startup changed config bytes: err=%v got=%q", err, got)
	}
	if discovery.Load() != 1 || inference.Load() != 0 {
		t.Fatalf("discovery=%d inference=%d", discovery.Load(), inference.Load())
	}
	if _, err := os.Stat(ModelCachePath()); !os.IsNotExist(err) {
		t.Fatal("startup persisted account discovery to shared cache")
	}
}

func TestContinuousCatalogStartupModelSurvivesFailedDiscovery(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	}))
	defer server.Close()
	ctx := context.Background()
	host, err := resolve(ctx, Args{Provider: "openai", Model: "gpt-refresh-offline", APIKey: "synthetic", BaseURL: server.URL, skipModelDiscovery: true}, true, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepareContinuousModelCapabilities(ctx, host, io.Discard); err != nil {
		t.Fatal(err)
	}
	host.continuousCatalog = newContinuousCatalog(host, io.Discard)
	engine := newContinuousEngine(host, nil, nil, func() *continuous.Service { return nil })
	if _, err := engine.Build(ctx, continuous.Conversation{Config: continuous.AgentConfig{Provider: host.Provider, Model: host.Model}}); err != nil {
		t.Fatalf("cannot build the selected startup model: %v", err)
	}
	if _, err := engine.Build(ctx, continuous.Conversation{Config: continuous.AgentConfig{Provider: host.Provider, Model: "gpt-refresh-unrelated"}}); err == nil {
		t.Fatal("unrelated unknown model was accepted")
	}
}

func TestContinuousCatalogRefreshSwitchLifecycle(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	const name = "refresh-switch-fixture"
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		wantAuth := ""
		if n == 2 {
			wantAuth = "Bearer synthetic-host-key"
		}
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != wantAuth {
			t.Error("discovery used an unexpected endpoint or crossed provider credentials")
		}
		if n == 2 {
			fmt.Fprint(w, `{"data":[{"id":"gpt-refresh-on-return"}]}`)
			return
		}
		fmt.Fprintf(w, `{"data":[{"id":"new-on-selection","context_window":%d},{"id":"same-provider-model"}]}`, 50000+int(n))
	}))
	defer server.Close()
	continuousRefreshProviders(t, map[string]provider.UserProvider{name: {BaseURL: server.URL + "/v1", Auth: "none", Discover: true}})
	host := Resolved{Provider: "openai", Model: "gpt-4o-mini", Credential: "synthetic-host-key", AuthMethod: "apikey", BaseURL: server.URL}
	catalog := newContinuousCatalog(host, io.Discard)
	host.continuousCatalog = catalog
	if _, err := provider.FindModel(name, "new-on-selection"); err == nil {
		t.Fatal("fixture model was known before discovery")
	}
	config := continuous.AgentConfig{Provider: name, Model: "new-on-selection"}
	selected, err := catalog.inference(context.Background(), host, config, true)
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 || selected.Provider != name || selected.Model != config.Model || selected.BaseURL != server.URL+"/v1" || selected.Credential != "" || !selected.HasCredential() || selected.MaxOutput != 4096 {
		t.Fatal("switch did not discover and resolve the selected keyless connection")
	}
	if got := continuousRefreshModel(t, name, config.Model); got.ContextWindow != 50001 {
		t.Fatalf("switch resolved before installing discovery: %+v", got)
	}
	// This is the actual engine-build path, not only direct manager calls.
	engine := newContinuousEngine(host, nil, nil, func() *continuous.Service { return nil })
	for _, model := range []string{config.Model, config.Model, "same-provider-model"} {
		if _, err := engine.Build(context.Background(), continuous.Conversation{Config: continuous.AgentConfig{Provider: name, Model: model}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := catalog.validateConfigChange(context.Background(), host, config, continuous.AgentConfig{Provider: name, Model: "same-provider-model"}); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 {
		t.Fatal("repeated builds or same-provider model selection rediscovered models")
	}
	// Startup was already prepared. A build for it is not a selection change.
	if _, err := continuousInference(context.Background(), host, continuous.AgentConfig{}); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 1 {
		t.Fatal("ordinary build refreshed startup provider")
	}
	// Unlike a custom provider's permissive fallback, OpenAI rejects unknown
	// IDs. The return switch must discover this ID BEFORE model validation.
	if _, err := provider.FindModel("openai", "gpt-refresh-on-return"); err == nil {
		t.Fatal("return-switch model was already known")
	}
	returned, err := catalog.inference(context.Background(), host, continuous.AgentConfig{Provider: "openai", Model: "gpt-refresh-on-return"}, true)
	if err != nil {
		t.Fatal(err)
	}
	if returned.Model != "gpt-refresh-on-return" || returned.Credential != host.Credential || returned.BaseURL != host.BaseURL {
		t.Fatal("return switch lost the selected model or startup connection")
	}
	if requests.Load() != 2 {
		t.Fatal("return to startup provider did not refresh")
	}
	// Another conversation stayed on the custom provider while the first
	// returned to OpenAI. A model-only change must not refresh it.
	if err := catalog.validateConfigChange(context.Background(), host, config, continuous.AgentConfig{Provider: name, Model: "same-provider-model"}); err != nil {
		t.Fatal(err)
	}
	if requests.Load() != 2 {
		t.Fatal("a different conversation's switch triggered discovery for a model-only change")
	}
	// Two conversations switching to the same provider each need discovery,
	// regardless of the last provider selected anywhere else in the host.
	for i := 0; i < 2; i++ {
		if err := catalog.validateConfigChange(context.Background(), host, continuous.AgentConfig{}, config); err != nil {
			t.Fatal(err)
		}
	}
	if requests.Load() != 4 || continuousRefreshModel(t, name, config.Model).ContextWindow != 50004 {
		t.Fatal("return switch reused stale capability metadata")
	}
}

// Unlike the existing single-marker helper, append records so repeated command
// execution cannot pass by overwriting an identical marker.
func TestContinuousCatalogRefreshCredentialHelper(t *testing.T) {
	if os.Getenv("ZOT_CONTINUOUS_REFRESH_CREDENTIAL_HELPER") != "1" {
		return
	}
	for i, arg := range os.Args {
		if arg == "--" && i+1 < len(os.Args) {
			f, err := os.OpenFile(os.Args[i+1], os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				os.Exit(2)
			}
			if _, err := f.WriteString("ran\n"); err != nil {
				os.Exit(3)
			}
			if err := f.Close(); err != nil {
				os.Exit(4)
			}
			fmt.Print("synthetic-command-key\n")
			os.Exit(0)
		}
	}
	os.Exit(5)
}

func TestContinuousCatalogRefreshCredentialsAreConnectionScoped(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	t.Setenv("ZOT_CONTINUOUS_REFRESH_CREDENTIAL_HELPER", "1")
	names := []string{"refresh-command-a", "refresh-command-b", "refresh-command-unrelated"}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-command-key" {
			t.Error("unexpected command-backed discovery request")
		}
		fmt.Fprint(w, `{"data":[{"id":"pinned"},{"id":"other"}]}`)
	}))
	defer server.Close()
	providers := map[string]provider.UserProvider{}
	creds := auth.Credentials{AdditionalAPIKeyCreds: map[string]auth.ProviderCreds{}}
	for _, name := range names {
		t.Setenv(strings.ToUpper(strings.ReplaceAll(name, "-", "_"))+"_API_KEY", "")
		providers[name] = provider.UserProvider{BaseURL: server.URL + "/v1", Discover: true, Models: []provider.UserModel{{ID: "pinned"}, {ID: "other"}}}
		creds.AdditionalAPIKeyCreds[name] = auth.ProviderCreds{APIKeyCommand: &auth.APIKeyCommand{Program: os.Args[0], Args: []string{"-test.run=^TestContinuousCatalogRefreshCredentialHelper$", "--", filepath.Join(ZotHome(), name)}}}
	}
	continuousRefreshProviders(t, providers)
	continuousRefreshJSON(t, AuthPath(), creds)
	host := Resolved{Provider: "openai", Model: "gpt-4o-mini", Credential: "synthetic-host-key", AuthMethod: "apikey"}
	catalog := newContinuousCatalog(host, io.Discard)
	host.continuousCatalog = catalog
	list := func() {
		t.Helper()
		models, err := continuousAvailableModels(context.Background(), host)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, m := range models {
			found[m.Provider] = true
		}
		for _, name := range names {
			if !found[name] {
				t.Fatalf("listing omitted lazy credential provider %s", name)
			}
		}
	}
	list()
	for _, name := range names {
		if _, err := os.Stat(filepath.Join(ZotHome(), name)); !os.IsNotExist(err) {
			t.Fatal("listing executed a credential command")
		}
	}
	previous := host.Provider
	for _, name := range []string{names[0], names[0], names[1], names[0], names[1]} {
		config := continuous.AgentConfig{Provider: name, Model: "pinned"}
		resolved, err := catalog.inference(context.Background(), host, config, name != previous)
		previous = name
		if err != nil {
			t.Fatal(err)
		}
		if resolved.Credential != "synthetic-command-key" || resolved.AuthMethod != "apikey" {
			t.Fatal("selected provider did not inherit its command credential")
		}
		for _, model := range []string{"pinned", "other", "pinned"} {
			if _, err := continuousInference(context.Background(), host, continuous.AgentConfig{Provider: name, Model: model}); err != nil {
				t.Fatal(err)
			}
		}
		list()
	}
	// Reload the host using its already-resolved command credential. Both the
	// reload probe and subsequent builds must reuse the lifetime catalog,
	// including credentials for the other provider selected before reload.
	reloadHost := catalog.connections[names[0]]
	reloadHost.Model = "pinned"
	reloadHost.continuousCatalog = catalog
	reloadArgs := Args{Mode: ModePrint, CWD: t.TempDir(), NoExt: true, NoMCP: true, NoTools: true, NoSkill: true, NoContextFiles: true}
	before := requests.Load()
	if before != 4 {
		t.Fatalf("selection discovery requests=%d, want 4", before)
	}
	for range 2 {
		engine, stop, err := loadContinuousEngineForHost(context.Background(), reloadArgs, reloadHost, nil, func() *continuous.Service { return nil })
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{names[0], names[1], names[1], names[0]} {
			for _, model := range []string{"pinned", "other"} {
				if _, err := engine.Build(context.Background(), continuous.Conversation{Config: continuous.AgentConfig{Provider: name, Model: model}}); err != nil {
					stop()
					t.Fatal(err)
				}
			}
		}
		stop()
		list()
	}
	if requests.Load() != before || reloadHost.continuousCatalog != catalog {
		t.Fatal("reload or repeated builds rediscovered or changed the lifetime catalog")
	}
	for _, name := range names[:2] {
		data, err := os.ReadFile(filepath.Join(ZotHome(), name))
		if err != nil || string(data) != "ran\n" {
			t.Fatalf("credential command for %s did not execute exactly once", name)
		}
	}
	if _, err := os.Stat(filepath.Join(ZotHome(), names[2])); !os.IsNotExist(err) {
		t.Fatal("selection or listing executed unrelated credentials")
	}
}

func TestContinuousCatalogRefreshSparseMetadataAndHistoricalIDs(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	const custom = "refresh-sparse-fixture"
	continuousRefreshProviders(t, map[string]provider.UserProvider{custom: {BaseURL: "http://127.0.0.1:1/v1", Auth: "none", Discover: true}})
	for _, name := range []string{custom, "github-copilot"} {
		t.Run(name, func(t *testing.T) {
			old := provider.Model{Provider: name, ID: "refresh-unknown-cached", DisplayName: "Cached model", Input: []string{"text", "image"}, ContextWindow: 98765, MaxOutput: 6789, API: provider.APIResponses, BaseURL: "http://127.0.0.1:1/routed", PriceInput: 1.25, PriceOutput: 2.5, PriceCacheRead: .125, PriceCacheWrite: .25, Source: "cache", Speculative: true}
			historical := old
			historical.ID = "refresh-historical-omitted"
			provider.SetManagedModelsForProvider(name, []provider.Model{old, historical})
			// Exercise the installer with truly ID-only metadata too: no adapter
			// supplied endpoint/name may erase the previous model routing.
			installContinuousModels(name, []provider.Model{{Provider: name, ID: old.ID}})
			wantSparse := old
			wantSparse.Source, wantSparse.Speculative = "live", false
			if got := continuousRefreshModel(t, name, old.ID); !reflect.DeepEqual(got, wantSparse) {
				t.Fatalf("ID-only install replaced managed metadata: %+v", got)
			}
			if got := continuousRefreshModel(t, name, historical.ID); !reflect.DeepEqual(got, historical) {
				t.Fatalf("ID-only install dropped historical metadata: %+v", got)
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.Method != http.MethodGet || r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "" {
					t.Error("unexpected sparse custom discovery request")
				}
				fmt.Fprint(w, `{"data":[{"id":"refresh-unknown-cached"}]}`)
			}))
			defer server.Close()
			if name == custom {
				if err := prepareContinuousModelCapabilities(context.Background(), Resolved{Provider: name, BaseURL: server.URL + "/v1"}, io.Discard); err != nil {
					t.Fatal(err)
				}
				if requests.Load() != 1 {
					t.Fatal("custom discovery did not run")
				}
			} else {
				// An uncurated Copilot ID with missing capabilities arrives as
				// sparse metadata. Intercept token exchange and discovery so no
				// real network or credentials can be used.
				original := http.DefaultTransport
				http.DefaultTransport = continuousCatalogTransport(func(r *http.Request) (*http.Response, error) {
					var body string
					switch r.URL.Host + r.URL.Path {
					case "api.github.com/copilot_internal/v2/token":
						body = fmt.Sprintf(`{"token":"synthetic-sparse-session","expires_at":%d}`, time.Now().Add(time.Hour).Unix())
					case "api.individual.githubcopilot.com/models":
						requests.Add(1)
						body = `{"data":[{"id":"refresh-unknown-cached","model_picker_enabled":true}]}`
					default:
						return nil, fmt.Errorf("unexpected synthetic request to %s", r.URL.Host)
					}
					return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
				})
				defer func() { http.DefaultTransport = original }()
				if err := prepareContinuousModelCapabilities(context.Background(), Resolved{Provider: name, Credential: "synthetic-sparse-pat", AuthMethod: "oauth"}, io.Discard); err != nil {
					t.Fatal(err)
				}
				if requests.Load() != 1 {
					t.Fatal("Copilot discovery did not run")
				}
				// Historical metadata must remain known even though omitted IDs
				// are no longer advertised as available on this account.
			}
			want := old
			want.Source, want.Speculative = "live", false
			want.DisplayName = old.ID
			if name == custom {
				// The custom adapter explicitly supplies the selected connection
				// endpoint; that override is not an omitted routing field.
				want.BaseURL = server.URL + "/v1"
			}
			if got := continuousRefreshModel(t, name, old.ID); !reflect.DeepEqual(got, want) {
				t.Fatalf("sparse discovery replaced cached metadata:\n got %+v\nwant %+v", got, want)
			}
			if got := continuousRefreshModel(t, name, historical.ID); !reflect.DeepEqual(got, historical) {
				t.Fatalf("discovery deleted or changed historical metadata: %+v", got)
			}
		})
	}
}

// Done is evaluated when inference enters its gate select. Observing it lets
// the test cancel a real gate waiter rather than merely a pre-canceled caller.
type continuousRefreshWaitingContext struct {
	context.Context
	observed chan struct{}
	notified atomic.Bool
}

func (c *continuousRefreshWaitingContext) Done() <-chan struct{} {
	if !c.notified.Swap(true) {
		close(c.observed)
	}
	return c.Context.Done()
}

func TestContinuousCatalogRefreshCancellationRequestAndGate(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	const name = "refresh-cancel-fixture"
	started := make(chan struct{})
	requestCanceled := make(chan struct{})
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-r.Context().Done():
			close(requestCanceled)
		case <-release:
		}
	}))
	defer server.Close()
	defer close(release)
	continuousRefreshProviders(t, map[string]provider.UserProvider{name: {BaseURL: server.URL, Auth: "none", Discover: true}})
	provider.SetManagedModelsForProvider(name, []provider.Model{{Provider: name, ID: "existing", Input: []string{"text", "image"}, ContextWindow: 12345}})
	host := Resolved{Provider: "openai", Model: "gpt-4o-mini", Credential: "synthetic"}
	catalog := newContinuousCatalog(host, io.Discard)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := catalog.inference(ctx, host, continuous.AgentConfig{Provider: name, Model: "existing"}, true)
		result <- err
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("discovery request never started")
	}
	// The active request owns the gate; a canceled waiter must return without
	// waiting for that request or resolving another connection.
	waitCtx, stopWait := context.WithCancel(context.Background())
	defer stopWait()
	observed := &continuousRefreshWaitingContext{Context: waitCtx, observed: make(chan struct{})}
	waiting := make(chan error, 1)
	go func() {
		_, err := catalog.inference(observed, host, continuous.AgentConfig{}, true)
		waiting <- err
	}()
	select {
	case <-observed.observed:
	case <-time.After(5 * time.Second):
		t.Fatal("waiter never reached the occupied gate")
	}
	stopWait()
	select {
	case err := <-waiting:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("waiting gate cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("canceled caller blocked behind discovery gate")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight request cancellation: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("request ignored cancellation")
	}
	select {
	case <-requestCanceled:
	case <-time.After(5 * time.Second):
		t.Fatal("HTTP request context was not canceled")
	}
	if len(catalog.gate) != 0 || catalog.attempted[name] {
		t.Fatal("canceled discovery left the gate held or marked discovery attempted")
	}
	if m := continuousRefreshModel(t, name, "existing"); m.ContextWindow != 12345 || m.SupportsVision() == nil || !*m.SupportsVision() {
		t.Fatal("cancellation cleared cached metadata")
	}
}

func TestContinuousCatalogRefreshOptionalErrorsRetainMetadata(t *testing.T) {
	if continuousRefreshIsolated(t) {
		return
	}
	for _, body := range []string{"sensitive-vendor-body synthetic-error-key", `{"data": "synthetic-error-key"}`} {
		t.Run(fmt.Sprintf("body-%d", len(body)), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasPrefix(body, "sensitive") {
					w.WriteHeader(http.StatusServiceUnavailable)
				}
				fmt.Fprint(w, body)
			}))
			defer server.Close()
			original := provider.Model{Provider: "openai", ID: "gpt-refresh-existing", Input: []string{"text", "image"}, ContextWindow: 54321, MaxOutput: 1234, Source: "cache"}
			provider.SetManagedModelsForProvider("openai", []provider.Model{original})
			var diagnostics bytes.Buffer
			host := Resolved{Provider: "openai", Credential: "synthetic-error-key", AuthMethod: "apikey", BaseURL: server.URL}
			if err := prepareContinuousModelCapabilities(context.Background(), host, &diagnostics); err != nil {
				t.Fatalf("optional failure became fatal: %v", err)
			}
			got := continuousRefreshModel(t, "openai", original.ID)
			if got.ContextWindow != original.ContextWindow || got.MaxOutput != original.MaxOutput || strings.Join(got.Input, ",") != "text,image" || got.Source != original.Source {
				t.Fatal("optional failure replaced existing metadata")
			}
			if !strings.Contains(diagnostics.String(), "discovery failed") || strings.Contains(diagnostics.String(), "synthetic-error-key") || strings.Contains(diagnostics.String(), "sensitive-vendor-body") || strings.Contains(diagnostics.String(), server.URL) {
				t.Fatal("optional failure diagnostics absent or exposed private response data")
			}
		})
	}
}
