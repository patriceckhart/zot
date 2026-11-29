package agent

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/patriceckhart/zot/packages/continuous"
	"github.com/patriceckhart/zot/packages/provider"
)

// prepareContinuousModelCapabilities discovers only the selected connection,
// before publishing a startup snapshot or accepting a provider switch. Optional
// failures never clear cached/user metadata or expose vendor response bodies.
func prepareContinuousModelCapabilities(ctx context.Context, host Resolved, diagnostics io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	discoveryCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	models, supported, err := provider.DiscoverSelectedModels(discoveryCtx, host.Provider, host.Credential, host.AuthMethod, host.BaseURL)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		fmt.Fprintln(diagnostics, "zot continuous host: selected provider model discovery failed; using existing capability metadata")
		return nil
	}
	if !supported {
		return nil
	}
	installContinuousModels(host.Provider, models)
	return nil
}

// ID-only responses promote availability, not guessed capability/limit data.
// MergeCatalog preserves curated routing/prices. Previously known metadata is
// retained when a response omits modalities; explicit user entries still win in
// the managed overlay. Account discoveries never enter the shared disk cache.
func installContinuousModels(name string, live []provider.Model) {
	known := map[string]provider.Model{}
	previous := provider.Known()
	for _, m := range previous {
		if m.Provider == name {
			known[m.ID] = m
		}
	}
	merged := map[string]provider.Model{}
	for _, m := range provider.MergeCatalog(live) {
		if m.Provider == name {
			merged[m.ID] = m
		}
	}
	models := make([]provider.Model, 0, len(live))
	ids := make([]string, 0, len(live))
	seen := map[string]bool{}
	_, custom := provider.CustomProviders()[name]
	custom = custom && !isBuiltinProvider(name)
	for _, l := range live {
		seen[l.ID] = true
		m := merged[l.ID]
		old, exists := known[l.ID]
		if exists && (name == "anthropic" || name == "openai" || name == "kimi" || name == "github-copilot" || name == "google" || custom) {
			m = old
			m.Source, m.Speculative = "live", false
			if l.DisplayName != "" {
				m.DisplayName = l.DisplayName
			}
			if len(l.Input) > 0 {
				m.Input = append([]string(nil), l.Input...)
			}
			if name == "google" || custom {
				if l.ContextWindow > 0 {
					m.ContextWindow = l.ContextWindow
				}
				if l.MaxOutput > 0 {
					m.MaxOutput = l.MaxOutput
				}
				if l.BaseURL != "" {
					m.BaseURL = l.BaseURL
				}
			}
		}
		if exists && len(l.Input) == 0 {
			m.Input = append([]string(nil), old.Input...)
		}
		models = append(models, m)
		ids = append(ids, l.ID)
	}
	// A list describes current availability, not a deletion of historical
	// metadata needed to restore durable conversations.
	for _, old := range previous {
		if old.Provider == name && !seen[old.ID] {
			models = append(models, old)
		}
	}
	provider.SetManagedModelsForProvider(name, models)
	if name == "github-copilot" {
		provider.SetModelAvailability(name, ids)
	}
}

// continuousCatalog owns host-lifetime connection credentials. Reads/builds
// reuse them; only first selection and provider changes trigger discovery.
// A context-aware gate coalesces parallel builds and bounds waiting callers.
// It is shared across engine reloads, not persisted or attached to SDK hosts.
type continuousCatalog struct {
	gate        chan struct{}
	connections map[string]Resolved
	attempted   map[string]bool
	diagnostics io.Writer
}

// continuousLocalBaseURL reads an endpoint without resolving its key command.
func continuousLocalBaseURL(name string) (string, error) {
	root, _, err := AuthStoreFor().EndpointCredential(name)
	if err != nil || root == "" {
		return "", err
	}
	if name == provider.LMStudioProviderID {
		root, err = provider.NormalizeLMStudioURL(root)
		if err != nil {
			return "", err
		}
		return root + "/v1", nil
	}
	return provider.LlamaCPPInferenceURL(root)
}

func newContinuousCatalog(host Resolved, diagnostics io.Writer) *continuousCatalog {
	host.continuousCatalog = nil
	return &continuousCatalog{gate: make(chan struct{}, 1), connections: map[string]Resolved{host.Provider: host}, attempted: map[string]bool{host.Provider: true}, diagnostics: diagnostics}
}

func continuousConfigProvider(host Resolved, config continuous.AgentConfig) string {
	if name := canonicalProvider(config.Provider); name != "" {
		return name
	}
	return host.Provider
}

func (c *continuousCatalog) validateConfigChange(ctx context.Context, host Resolved, previous, proposed continuous.AgentConfig) error {
	changed := continuousConfigProvider(host, previous) != continuousConfigProvider(host, proposed)
	_, err := c.inference(ctx, host, proposed, changed)
	return err
}

func (c *continuousCatalog) inference(ctx context.Context, host Resolved, config continuous.AgentConfig, providerChanged bool) (Resolved, error) {
	select {
	case c.gate <- struct{}{}:
	case <-ctx.Done():
		return Resolved{}, ctx.Err()
	}
	defer func() { <-c.gate }()
	if err := ctx.Err(); err != nil {
		return Resolved{}, err
	}
	name := continuousConfigProvider(host, config)
	if err := CheckProviderEnabled(name); err != nil {
		return Resolved{}, err
	}
	if !isKnownProvider(name) {
		return Resolved{}, fmt.Errorf("unknown provider %q", name)
	}
	connection, ok := c.connections[name]
	if !ok {
		connection = Resolved{Provider: name}
		custom, isCustom := provider.CustomProviders()[name]
		if isCustom && custom.NoAuth && !isBuiltinProvider(name) {
			connection.credentialOptional = true
		} else if name == "ollama" {
			connection.Credential, connection.AuthMethod = "ollama", "apikey"
		} else {
			var err error
			connection.Credential, connection.AuthMethod, connection.AccountID, err = ResolveCredentialFullContext(ctx, name, "")
			if err != nil && (isBuiltinProvider(name) || CredentialAvailable(name)) {
				return Resolved{}, err
			}
			connection.credentialOptional = err != nil
		}
		if name == provider.LMStudioProviderID || name == provider.LlamaCPPProviderID {
			var err error
			connection.BaseURL, err = continuousLocalBaseURL(name)
			if err != nil {
				return Resolved{}, err
			}
		}
		c.connections[name] = connection
	}
	if !c.attempted[name] || providerChanged {
		if err := prepareContinuousModelCapabilities(ctx, connection, c.diagnostics); err != nil {
			return Resolved{}, err
		}
		c.attempted[name] = true
	}
	config.Provider = name
	if config.Model == "" {
		if name == host.Provider {
			config.Model = host.Model
		} else {
			config.Model = defaultModelForProvider(name)
		}
	}
	// Use fresh limits when available, but do not reject the startup model
	// simply because optional discovery failed or omitted it.
	if name == host.Provider && config.Model == host.Model {
		if _, err := provider.FindModel(name, config.Model); err != nil {
			return connection, nil
		}
	}
	connection.Model = ""
	return continuousInference(ctx, connection, config)
}
