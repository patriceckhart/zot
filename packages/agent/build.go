package agent

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	zotdocs "github.com/patriceckhart/zot"
	"github.com/patriceckhart/zot/packages/agent/codemode"
	"github.com/patriceckhart/zot/packages/agent/extensions"
	"github.com/patriceckhart/zot/packages/agent/skills"
	"github.com/patriceckhart/zot/packages/agent/tools"
	"github.com/patriceckhart/zot/packages/core"
	"github.com/patriceckhart/zot/packages/provider"
)

// ContextFile is an instruction file loaded into the system prompt.
type ContextFile struct {
	Path    string
	Content string
}

// Resolved is the effective configuration after merging CLI, config, defaults.
type Resolved struct {
	Provider    string
	Model       string
	Credential  string // api key or oauth access token
	AuthMethod  string // "apikey" | "oauth" | "" (no credential yet)
	AccountID   string // ChatGPT account id (for openai oauth), "" otherwise
	BaseURL     string
	InsecureTLS bool
	CWD         string
	Reasoning   string
	Temperature *float32

	ToolRegistry           core.Registry
	ToolSummary            []ToolSummary
	SystemPrompt           string
	CompactionPrompt       string
	CompactionInstructions string
	CompactionMode         string
	MaxSteps               int
	Sandbox                *tools.Sandbox

	// MaxOutput is the resolved model's maximum output-token budget
	// (from the catalog). Passed to the agent so each turn requests
	// the model's full output capacity instead of the provider's
	// conservative default (e.g. Bedrock's 4096, which truncates
	// long writes/edits with stopReason=length).
	MaxOutput int

	// SkillTool is the on-demand skill loader registered with the
	// agent's tool registry, or nil if no SKILL.md files were
	// discovered. Exposed so the tui can list / preview skills.
	SkillTool *skills.Tool

	// SkillDiagnostics records non-fatal skill discovery failures and
	// shadowing decisions so each host mode can report them appropriately.
	SkillDiagnostics []string

	// ContextFiles records the AGENTS.md files appended to SystemPrompt,
	// in effective load order. Interactive mode uses this metadata to make
	// otherwise invisible startup context inspectable without adding fake
	// messages to the provider transcript.
	ContextFiles []ContextFile

	// Bookkeeping for MergeExtensionTools. Captured at Resolve time
	// so the system prompt can be rebuilt later without re-running
	// resolve.
	continuousCatalog     *continuousCatalog
	credentialOptional    bool
	openRouterServerTools bool
	systemAppend          []string
	systemCustom          string
	systemCustomSet       bool
	toolDescriptions      map[string]string
}

// HasCredential reports whether the resolved configuration can create a client.
// Configured custom endpoints may intentionally omit an API credential.
func (r Resolved) HasCredential() bool {
	return r.Credential != "" || r.credentialOptional
}

// MergeExtensionTools folds every tool registered by an extension
// into r's ToolRegistry and re-renders the system prompt's tool
// summary so the model sees both built-in and extension tools.
//
// Idempotent: calling twice with the same manager state has no
// effect on the second pass (existing names are preserved). Built-in
// tools always win on conflict.
func (r *Resolved) MergeExtensionTools(mgr ExtensionToolSource) {
	// Refresh even when no tools are registered, for example skill-only
	// bundles or a reload that removed the last extension.
	var roots []string
	if source, ok := mgr.(interface{ ReadOnlyRoots() []string }); ok {
		roots = source.ReadOnlyRoots()
	}
	r.Sandbox.SetReadOnlyRoots(roots)
	if mgr == nil {
		return
	}
	infos := mgr.Tools()
	if len(infos) == 0 {
		return
	}
	changed := false
	for _, info := range infos {
		if _, exists := r.ToolRegistry[info.Name]; exists {
			continue
		}
		r.ToolRegistry[info.Name] = mgr.NewExtensionTool(info)
		changed = true
	}
	if !changed {
		return
	}
	// Re-render the system prompt with the merged tool list. Skill
	// addendum is preserved by walking the existing append slice.
	append_ := r.systemAppend
	r.SystemPrompt = BuildSystemPrompt(SystemPromptOpts{
		CWD:        r.CWD,
		Tools:      toolSummariesFromRegistry(r.ToolRegistry, r.toolDescriptions),
		Custom:     r.systemCustom,
		CustomSet:  r.systemCustomSet,
		Append:     append_,
		ZotDocsDir: filepath.Join(ZotHome(), "docs"),
	})
}

// ExtensionToolSource is the slice of the extension manager that
// MergeExtensionTools needs. Lives here as an interface so the
// build package doesn't import packages/agent/extensions (which
// imports core, which imports... avoid the cycle).
type ExtensionToolSource interface {
	Tools() []ExtensionToolInfo
	NewExtensionTool(info ExtensionToolInfo) core.Tool
}

// ExtensionToolInfo mirrors extensions.ToolInfo so we can declare
// ExtensionToolSource here without importing the extensions
// package. The cli wires a tiny adapter to bridge them.
type ExtensionToolInfo struct {
	Extension   string
	Name        string
	Description string
	Schema      []byte
	Deferred    bool
	Interactive bool
}

// toolSummariesFromRegistry rebuilds the system-prompt tool list
// from a (possibly extended) registry, using cached descriptions for
// the human-readable summary text.
func toolSummariesFromRegistry(reg core.Registry, cached map[string]string) []ToolSummary {
	out := make([]ToolSummary, 0, len(reg))
	for name, t := range reg {
		if d, ok := t.(interface{ Deferred() bool }); ok && d.Deferred() {
			continue
		}
		desc := t.Description()
		if d, ok := cached[name]; ok && d != "" {
			desc = d
		}
		out = append(out, ToolSummary{Name: name, Description: desc})
	}
	return out
}

// defaultModelForProvider returns the model id zot prefers when the
// caller didn't pick one. Mirrors the per-provider switch used at
// multiple points in Resolve; centralised so the unknown-model
// recovery path and the no-model-configured path can't drift.
//
// Returns the empty string for "ollama", which has no built-in
// default — the caller is expected to special-case ollama and
// error or use whatever the user passed.
func defaultModelForProvider(prov string) string {
	return defaultModelForEndpoint(prov, "")
}

func defaultModelForEndpoint(prov, baseURL string) string {
	switch prov {
	case "anthropic":
		return provider.DefaultModel.ID
	case "openai", "openai-responses":
		// Preserve gateway routing and protocol, including endpoint errors
		// that Resolve must report instead of falling back to OpenAI.
		const previous = "gpt-5"
		if baseURL != "" || provider.CustomProviders()[prov].BaseURL != "" || provider.ConfiguredBaseURLError(prov, previous) != nil {
			return previous
		}
		m, err := provider.FindModel(prov, previous)
		if err == nil && m.Source == "user" && m.BaseURL != "" {
			return previous
		}
		return "gpt-6.2-sol"
	case "openai-codex":
		return "gpt-5.5"
	case "kimi":
		return "kimi-for-coding"
	case "deepseek":
		return "deepseek-v4-pro"
	case "google":
		return "gemini-3.1-flash-lite"
	case "ollama", provider.LlamaCPPProviderID, provider.LMStudioProviderID:
		return ""
	case "moonshotai", "moonshotai-cn":
		return "kimi-k2.6"
	case provider.QwenTokenPlanID, provider.QwenTokenPlanCNID, provider.QwenTokenPlanIndividualID, provider.QwenTokenPlanIndividualCNID:
		return provider.QwenTokenPlanDefaultModel
	case "cerebras":
		return "qwen-3-235b-a22b-instruct-2507"
	case "groq":
		return "llama-3.3-70b-versatile"
	case "xai":
		return "grok-4.5"
	case "together":
		return "Qwen/Qwen3-Coder-480B-A35B-Instruct"
	case "huggingface":
		return "moonshotai/Kimi-K2-Instruct"
	case "openrouter":
		return "anthropic/claude-sonnet-4.5"
	case "gondola":
		return "kimi-k3"
	case "yolo-auto":
		return "qwen3.8-flash"
	case "cheaperinference":
		return "gpt-5.4-mini"
	case "opper":
		return "claude-sonnet-4-6"
	case "runcrate":
		return "deepseek-ai/DeepSeek-V4.1-Flash"
	case "cloudgpu":
		return "deepseek-v4-flash"
	case "martllm":
		return "deepseek/deepseek-v4-flash"
	case "impact-relay":
		return "qwen3.8-27b-free"
	case "atlascloud":
		return "deepseek-ai/deepseek-v4-flash"
	case "atlara":
		return "DeepSeek-V4.1-Flash"
	case "quicksilverpro":
		return "deepseek-v4.1-flash-1214"
	case "mistral":
		return "mistral-large-latest"
	case "zai":
		return "glm-4.7"
	case "xiaomi", "xiaomi-token-plan-ams", "xiaomi-token-plan-cn", "xiaomi-token-plan-sgp":
		return "mimo-v2.5"
	case "minimax", "minimax-cn":
		return "MiniMax-M3.1-Flash"
	case "fireworks":
		return "accounts/fireworks/models/kimi-k2p6"
	case "vercel-ai-gateway":
		return "anthropic/claude-sonnet-4.5"
	case "opencode":
		return "claude-sonnet-4-5"
	case "opencode-go":
		return "kimi-k2.6"
	case "amazon-bedrock":
		return "anthropic.claude-sonnet-4-5-20250929-v1:0"
	case "google-vertex":
		return "gemini-2.5-pro"
	case "azure-openai-responses":
		return "gpt-5"
	case "github-copilot":
		return "claude-sonnet-5"
	default:
		// Custom providers: pick the first model from the catalog for
		// that provider, or fall back to the global default.
		if models := provider.ModelsForProvider(prov); len(models) > 0 {
			return models[0].ID
		}
		return provider.DefaultModel.ID
	}
}

// knownProviders is the set of provider ids zot recognises. Used by
// Resolve to validate args.Provider, by extension-callers, and by the
// auto-fallback logic that picks any logged-in provider when the user's
// preferred one has no credentials.
var knownProviders = []string{
	"anthropic", "openai", "openai-codex", "openai-responses", "kimi", "deepseek", "google", "ollama", provider.LlamaCPPProviderID, provider.LMStudioProviderID,
	"moonshotai", "moonshotai-cn", provider.QwenTokenPlanID, provider.QwenTokenPlanCNID, provider.QwenTokenPlanIndividualID, provider.QwenTokenPlanIndividualCNID,
	"cerebras", "groq", "xai", "together", "huggingface", "openrouter", "gondola", "yolo-auto", "cheaperinference", "opper", "runcrate", "cloudgpu", "martllm", "impact-relay", "atlascloud", "atlara", "quicksilverpro",
	"mistral", "zai",
	"xiaomi", "xiaomi-token-plan-ams", "xiaomi-token-plan-cn", "xiaomi-token-plan-sgp",
	"minimax", "minimax-cn",
	"fireworks", "vercel-ai-gateway",
	"opencode", "opencode-go",
	"amazon-bedrock", "google-vertex", "azure-openai-responses",
	"github-copilot", "cloudflare-workers-ai", "cloudflare-ai-gateway",
}

func isKnownProvider(name string) bool {
	for _, p := range knownProviders {
		if p == name {
			return true
		}
	}
	_, ok := provider.CustomProviders()[name]
	return ok
}

// isBuiltinProvider reports whether name is in the hardcoded
// knownProviders list (not a user-defined custom provider).
func isBuiltinProvider(name string) bool {
	for _, p := range knownProviders {
		if p == name {
			return true
		}
	}
	return false
}

// providerAliases maps common short / alternate provider names to the
// canonical id in knownProviders. Users (and other agents) reach for
// "bedrock" or "vertex" far more naturally than the fully-qualified
// "amazon-bedrock" / "google-vertex"; without this mapping an alias is
// treated as an unknown provider and Resolve silently falls back to
// anthropic, producing a misleading "no credential for anthropic" error
// after the user explicitly picked, say, bedrock.
var providerAliases = map[string]string{
	"bedrock":      "amazon-bedrock",
	"aws-bedrock":  "amazon-bedrock",
	"amazon":       "amazon-bedrock",
	"vertex":       "google-vertex",
	"gcp-vertex":   "google-vertex",
	"gemini":       "google",
	"googleai":     "google",
	"google-ai":    "google",
	"azure":        "azure-openai-responses",
	"azure-openai": "azure-openai-responses",
	"copilot":      "github-copilot",
	"github":       "github-copilot",
	"codex":        "openai-codex",
	"moonshot":     "moonshotai",
	"kimi-code":    "kimi",
	"ai-gateway":   "vercel-ai-gateway",
	"vercel":       "vercel-ai-gateway",
	"cloudflare":   "cloudflare-workers-ai",
	"workers-ai":   "cloudflare-workers-ai",
	"hf":           "huggingface",
	"llama":        provider.LlamaCPPProviderID,
	"llamacpp":     provider.LlamaCPPProviderID,
	// Former ids of renamed providers. Saved configs keep resolving.
	"uberllm": "martllm",
}

// canonicalProvider normalises a user-supplied provider name: trims
// surrounding whitespace, lower-cases it, and resolves any known alias
// to its canonical id. Unknown names are returned trimmed/lower-cased
// and unchanged so the existing unknown-provider handling still runs.
func canonicalProvider(name string) string {
	n := strings.ToLower(strings.TrimSpace(name))
	if n == "" {
		return n
	}
	if canon, ok := providerAliases[n]; ok {
		return canon
	}
	return n
}

// Resolve merges args, config, and env into a Resolved set.
//
// Unlike the earlier version, Resolve NEVER returns an error for
// missing credentials: the TUI can start without them and launch a
// login flow. requireCred controls whether missing credentials are a
// hard error (used by print/json modes).
func Resolve(args Args, requireCred bool) (Resolved, error) {
	return resolve(context.Background(), args, requireCred, false)
}

// resolve can stop after inference configuration, without rebuilding tools or
// reading project context. Continuous conversations use that path when routing.
func resolve(ctx context.Context, args Args, requireCred, inferenceOnly bool) (Resolved, error) {
	if err := args.CodemodeSettings.Validate(); err != nil {
		return Resolved{}, err
	}
	cfg, err := LoadConfig()
	if err != nil {
		return Resolved{}, err
	}

	// User-requested provider (explicit > config > default).
	// Normalise common aliases (e.g. "bedrock" -> "amazon-bedrock")
	// before validation so an alias is never mistaken for an unknown
	// provider and silently downgraded to anthropic.
	argProvider := canonicalProvider(args.Provider)
	provName := firstNonEmpty(argProvider, canonicalProvider(cfg.Provider), "anthropic")
	if err := CheckProviderEnabled(provName); err != nil {
		return Resolved{}, err
	}
	if err := provider.ConfiguredBaseURLError(provName, firstNonEmpty(args.Model, cfg.Model)); err != nil {
		return Resolved{}, err
	}
	if !isKnownProvider(provName) {
		if args.skipModelDiscovery {
			return Resolved{}, fmt.Errorf("unknown provider %q", provName)
		}
		// Unknown provider (maybe removed or renamed). Fall back to
		// the first provider that has credentials, or anthropic.
		// Custom providers (from models.json) are already accepted
		// by isKnownProvider, so we only reach here for truly unknown
		// names.
		provName = "anthropic"
		if CredentialAvailable("openai") {
			provName = "openai"
		}
		if CredentialAvailable("openai-codex") {
			provName = "openai-codex"
		}
		if CredentialAvailable("kimi") {
			provName = "kimi"
		}
		if CredentialAvailable("deepseek") {
			provName = "deepseek"
		}
		if CredentialAvailable("anthropic") {
			provName = "anthropic"
		}
		if err := CheckProviderEnabled(provName); err != nil {
			return Resolved{}, err
		}
		// Reset the saved config so this doesn't keep happening.
		cfg.Provider = provName
		cfg.Model = ""
		_ = SaveConfig(cfg)
	}

	var (
		cred      string
		method    string
		accountID string
		credErr   error
	)
	customCfg, customProvider := provider.CustomProviders()[provName]
	keylessCustom := customProvider && !isBuiltinProvider(provName) && customCfg.NoAuth
	if keylessCustom {
		// Explicit keyless configuration takes precedence over CLI, env, and
		// stored credentials. Never execute a stored API key command.
	} else if args.inheritedCredentialResolved || args.inheritedCredential != "" {
		cred = args.inheritedCredential
		method = args.inheritedAuthMethod
		accountID = args.inheritedAccountID
	} else if provName == "ollama" {
		cred = firstNonEmpty(args.APIKey, "ollama")
		method = "apikey"
	} else {
		cred, method, accountID, credErr = ResolveCredentialFullContext(ctx, provName, args.APIKey)
	}

	// Persist --api-key for custom providers so subsequent runs don't
	// need to pass it again.
	if !inferenceOnly && !isBuiltinProvider(provName) && !keylessCustom && args.APIKey != "" {
		if store := AuthStoreFor(); store != nil {
			_ = store.SetAPIKey(provName, args.APIKey)
		}
	}

	// If the user did NOT explicitly pick a provider (neither via --provider
	// nor by saving one in config.json) and the default one has no
	// credentials, auto-fall-back to whichever provider is actually logged
	// in. That way running plain `zot` after `/login` (any provider) never
	// shows a "not logged in" banner.
	//
	// Critical: when the user HAS saved a provider in config.json (e.g.
	// "deepseek" with "deepseek-v4-flash"), that choice is respected even
	// if no credential is found — the tui will show the login dialog or
	// surface a clear credential error rather than silently switching to
	// a completely different provider and model.
	// autoFellBack tracks whether the provider was changed by the
	// auto-fallback loop (no explicit provider from CLI or config,
	// and the default had no credentials). When false, the provider
	// came from the user's explicit choice (--provider or config.json)
	// and must be respected, including any model id that may belong
	// to a different provider in the catalog — for example when using
	// a gateway/router like OpenRouter with "deepseek/deepseek-v4-flash".
	var autoFellBack bool
	userPickedProvider := args.Provider != "" || cfg.Provider != ""
	if credErr != nil && !userPickedProvider && provName != "ollama" {
		autoFellBack = true
		// Scan every known provider (not a hardcoded subset) so any
		// env-based credential is discovered, e.g. an env-only
		// amazon-bedrock setup (AWS_BEARER_TOKEN_BEDROCK / AWS_PROFILE /
		// IAM keys) when no config.json pins the provider, such as after
		// pointing ZOT_HOME at a fresh home dir. Iteration order of
		// knownProviders defines fallback priority. Local providers without a
		// default model are skipped because selecting either one here would
		// fail before the user can choose a model.
		for _, other := range knownProviders {
			if other == provName || other == "ollama" || other == provider.LlamaCPPProviderID || other == provider.LMStudioProviderID {
				continue
			}
			// An endpoint override alone does not opt in to forwarding a Qwen key.
			qwenKey, _ := provider.QwenTokenPlanEnvKeys(other)
			if args.BaseURL != "" && qwenKey != "" {
				continue
			}
			if !CredentialAvailable(other) {
				continue
			}
			c, m, a, err := ResolveCredentialFull(other, args.APIKey)
			provName = other
			cred, method, accountID, credErr = c, m, a, err
			break
		}
	}

	model := firstNonEmpty(args.Model, cfg.Model)
	if model == "" {
		if provName == "ollama" || provName == provider.LlamaCPPProviderID || provName == provider.LMStudioProviderID {
			return Resolved{}, fmt.Errorf("%s requires --model or a model selected from its manager", provName)
		}
		model = defaultModelForEndpoint(provName, args.BaseURL)
	}
	// If the resolved model belongs to a different provider (e.g. config
	// says gpt-5 but we auto-fell back to anthropic), pick that provider's
	// default. This override only fires when the provider was auto-fallback-
	// changed, NOT when the user explicitly configured the pair — gateway/
	// router providers (openrouter, vercel-ai-gateway, etc.) can serve
	// models from any provider in the catalog.
	if autoFellBack && provName != "ollama" {
		if m, err := provider.FindModel("", model); err == nil && m.Provider != provName {
			model = defaultModelForEndpoint(provName, args.BaseURL)
		}
	}
	if err := provider.ConfiguredBaseURLError(provName, model); err != nil {
		return Resolved{}, err
	}
	if !args.skipModelDiscovery && provName == provider.LMStudioProviderID && LMStudioConfigured() {
		// Restore transient metadata when resuming a local model after restart.
		_ = RefreshLMStudioModels(ctx)
	}
	if !args.skipModelDiscovery && isDiscoverableCustomProvider(provName) {
		if _, err := provider.FindModel(provName, model); err != nil {
			// Same restore for discovery-enabled custom providers. Skipped
			// when the model is already known to avoid a probe per launch.
			_ = RefreshCustomProviderModels(ctx)
		}
	}
	resolvedModel, err := provider.FindModel(provName, model)
	if err != nil && provName == "xai" {
		// Discovery is asynchronous. Preserve explicit and saved IDs, leaving
		// unpublished output limits unset and validation to the API.
		resolvedModel = provider.UnlistedXAIModel(model)
		err = nil
	}
	if err != nil && (provName == "ollama" || provName == provider.LlamaCPPProviderID || provName == provider.LMStudioProviderID) {
		// Local providers are intentionally open-catalogue: any model id the
		// configured server understands is valid, even if it is not cached.
		resolvedModel = provider.Model{
			Provider:      provName,
			ID:            model,
			DisplayName:   model,
			ContextWindow: 128000,
			MaxOutput:     16384,
			BaseURL:       args.BaseURL,
			Source:        provName,
		}
		if provName == provider.LMStudioProviderID {
			resolvedModel.ContextWindow = 32768
			resolvedModel.MaxOutput = 4096
		}
		err = nil
	}
	// Cheaper Inference uses plain model IDs across multiple labs. Preserve
	// explicit selections before asynchronous discovery completes, rather than
	// substituting the seed model. The server validates unknown IDs.
	if err != nil && provName == "cheaperinference" {
		resolvedModel = provider.Model{
			Provider: provName, ID: model, DisplayName: model,
			ContextWindow: 32768, MaxOutput: 4096, Source: "gateway",
		}
		err = nil
	}
	// Opper takes bare pool names (claude-sonnet-4-6) and pinned
	// provider/model IDs. Preserve explicit selections before asynchronous
	// discovery completes; the gateway validates unknown IDs.
	if err != nil && provName == "opper" {
		resolvedModel = provider.Model{
			Provider: provName, ID: model, DisplayName: model,
			ContextWindow: 32768, MaxOutput: 4096, Source: "gateway",
		}
		err = nil
	}
	// Runcrate model IDs are vendor/model. Preserve route-qualified explicit
	// selections before asynchronous discovery completes; the API validates
	// unknown IDs. Plain unknown values still fall back to the default.
	if err != nil && provName == "runcrate" && isGatewayRoutedModelID(model) {
		resolvedModel = provider.Model{
			Provider: provName, ID: model, DisplayName: model,
			ContextWindow: 32768, MaxOutput: 4096, Source: "gateway",
		}
		err = nil
	}
	// Keep routed MartLLM and Atlas Cloud model IDs before discovery completes.
	if err != nil && (provName == "martllm" || provName == "atlascloud") && isGatewayRoutedModelID(model) {
		resolvedModel = provider.Model{
			Provider: provName, ID: model, DisplayName: model,
			ContextWindow: 32768, MaxOutput: 4096, Source: "gateway",
		}
		err = nil
	}
	// CloudGPU, Impact Relay, Atlara and QuickSilver Pro model IDs can be bare
	// names that match another provider's catalog entry (Atlara also serves
	// vendor/model IDs). Preserve explicit selections before asynchronous
	// discovery completes; the API validates unknown IDs.
	if err != nil && (provName == "cloudgpu" || provName == "impact-relay" || provName == "atlara" || provName == "quicksilverpro") {
		resolvedModel = provider.Model{
			Provider: provName, ID: model, DisplayName: model,
			ContextWindow: 32768, MaxOutput: 4096, Source: "gateway",
		}
		err = nil
	}
	// Custom providers are open-catalogue like ollama: any model id the
	// endpoint understands is valid. Use the provider-level base URL.
	if err != nil {
		if cfg, ok := provider.CustomProviders()[provName]; ok {
			resolvedModel = provider.Model{
				Provider:    provName,
				ID:          model,
				DisplayName: model,
				BaseURL:     cfg.BaseURL,
				Source:      "user",
			}
			err = nil
		}
	}
	if cfg, ok := provider.CustomProviders()[provName]; ok && err == nil && resolvedModel.BaseURL == "" && cfg.BaseURL != "" {
		// Fall back to the provider-level base URL when the model does
		// not define its own endpoint.
		resolvedModel.BaseURL = cfg.BaseURL
	}
	if err != nil && args.skipModelDiscovery {
		// Continuous startup discovers after resolving the connection. Keep
		// explicit/saved IDs without repairing config or guessing capabilities.
		resolvedModel = provider.Model{Provider: provName, ID: model, DisplayName: model}
		err = nil
	}
	if err != nil {
		// The model the user (or persisted config) asked for is no
		// longer in the active catalogue — they probably removed it
		// from their models.json or upgraded zot and the id changed.
		// Refusing to launch is the wrong move: it strands the user
		// with no way to even open the TUI and pick a new model.
		// Fall back to the provider's default, warn on stderr, and,
		// when the stale id came from the persisted config (not an
		// explicit --model flag), repair the config so the warning
		// doesn't repeat on every launch.

		// Gateway providers can accept route-qualified ids that are not in
		// zot's local catalog yet, for example OpenRouter's
		// "deepseek/deepseek-v4-flash". Preserve only route-qualified ids;
		// plain unknown values are likely typos and should still fall back.
		if isGatewayProvider(provName) && isGatewayRoutedModelID(model) {
			resolvedModel = provider.Model{
				Provider:      provName,
				ID:            model,
				DisplayName:   model,
				ContextWindow: 1000000,
				MaxOutput:     64000,
				BaseURL:       "",
				Source:        "gateway",
			}
			err = nil
			// Don't repair config — the routed model id may be valid upstream.
		} else {
			fallback := defaultModelForEndpoint(provName, args.BaseURL)
			fm, ferr := provider.FindModel(provName, fallback)
			if ferr != nil {
				// Even the provider default is gone (catastrophic
				// catalogue trim). Last resort: any model on this
				// provider, then the global DefaultModel.
				if candidates := provider.ModelsForProvider(provName); len(candidates) > 0 {
					fm = candidates[0]
					ferr = nil
				} else {
					fm = provider.DefaultModel
					ferr = nil
				}
			}
			if err := provider.ConfiguredBaseURLError(provName, fm.ID); err != nil {
				return Resolved{}, err
			}
			fmt.Fprintf(os.Stderr,
				"zot: model %q is not in the active catalogue; using %q instead. Pick a different model with --model or /model.\n",
				model, fm.ID)
			if args.Model == "" && cfg.Model == model {
				cfg.Model = fm.ID
				_ = SaveConfig(cfg)
			}
			resolvedModel = fm
			model = fm.ID
		}
	}

	// Discovered custom-provider models inherit the user's models.json
	// endpoint, so they count as explicit for --insecure scoping too.
	discoveredCustom := resolvedModel.Source == "live" && isDiscoverableCustomProvider(provName)
	explicitBaseURL := args.BaseURL != "" || ((resolvedModel.Source == "user" || discoveredCustom) && resolvedModel.BaseURL != "")

	// If the model defines a base URL (e.g. local ollama) and the
	// user didn't pass --base-url, use the model's URL. For ollama,
	// keep http://localhost:11434 as a fallback only after the model
	// metadata has had a chance to provide a custom baseUrl.
	if args.BaseURL == "" && resolvedModel.BaseURL != "" && (provName != provider.LMStudioProviderID || resolvedModel.Source == "user") {
		// LM Studio discovery can retain an older snapshot on failure.
		// Use its currently registered endpoint below, never a stale URL
		// with the credentials for a newly registered server.
		args.BaseURL = resolvedModel.BaseURL
	}
	if args.BaseURL == "" && provName == "ollama" {
		args.BaseURL = "http://localhost:11434"
	}
	if args.BaseURL == "" && args.skipModelDiscovery && (provName == provider.LMStudioProviderID || provName == provider.LlamaCPPProviderID) {
		// Credential resolution above already executed any selected key command.
		// Read only endpoint configuration rather than executing it again.
		var endpointErr error
		args.BaseURL, endpointErr = continuousLocalBaseURL(provName)
		if endpointErr != nil {
			return Resolved{}, endpointErr
		}
	}
	if args.BaseURL == "" && !args.skipModelDiscovery && provName == provider.LMStudioProviderID {
		root, _, configErr := resolveLMStudioConfig(ctx, apiKeyCommandExecute)
		if configErr != nil {
			return Resolved{}, configErr
		}
		if root != "" {
			args.BaseURL = root + "/v1"
		}
	}
	if args.BaseURL == "" && !args.skipModelDiscovery && provName == provider.LlamaCPPProviderID {
		managementURL, _, configErr := resolveLlamaCPPConfig(ctx, apiKeyCommandExecute)
		if configErr != nil {
			return Resolved{}, configErr
		}
		if managementURL != "" {
			var baseErr error
			args.BaseURL, baseErr = provider.LlamaCPPInferenceURL(managementURL)
			if baseErr != nil {
				return Resolved{}, baseErr
			}
		}
	}
	if args.BaseURL == "" && (provName == provider.LlamaCPPProviderID || provName == provider.LMStudioProviderID) {
		endpointErr := fmt.Errorf("%s requires a server URL registered through /login or an explicit --base-url", provName)
		if requireCred || inferenceOnly {
			return Resolved{}, endpointErr
		}
		// Keep interactive startup available after logout, but never build
		// a local client without an endpoint, even with an explicit API key.
		cred, method, accountID = "", "", ""
		credErr = endpointErr
	}

	// Insecure TLS is intentionally scoped to explicit custom endpoints.
	// Built-in provider base URLs, auth calls, and model discovery keep normal
	// certificate verification even when --insecure is present.
	insecureTLS := (args.InsecureTLS || cfg.Insecure) && explicitBaseURL

	// Routed built-in providers require their own credentials even if their
	// catalog entry has a base URL. Never synthesize a local placeholder for a
	// remote connection selected by a continuous conversation.
	if inferenceOnly && credErr != nil && ((isBuiltinProvider(provName) && provName != "ollama") || CredentialAvailable(provName)) {
		return Resolved{}, credErr
	}

	// If the model has a base URL, credentials are optional (local
	// models like ollama don't need real API keys).
	credentialOptional := false
	if keylessCustom {
		if args.BaseURL == "" {
			return Resolved{}, fmt.Errorf("custom provider %q has auth none but no base URL", provName)
		}
		credentialOptional = true
	} else if resolvedModel.BaseURL != "" && credErr != nil {
		if _, isCustom := provider.CustomProviders()[provName]; isCustom {
			// A custom endpoint may be configured for keyless access. Keep the
			// credential empty so the provider does not send a placeholder token.
			credentialOptional = true
		} else {
			cred = "ollama"
			if provName == "amazon-bedrock" {
				// The default AWS CLI profile is resolved by the Bedrock client,
				// not the general credential resolver. Never pass the local-model
				// placeholder as a bearer token.
				cred = "<aws>"
			}
		}
		credErr = nil
		requireCred = false
	}

	if credErr != nil && requireCred {
		return Resolved{}, fmt.Errorf("%w; set %s_API_KEY, pass --api-key, or run `zot` and /login",
			credErr, envVarName(provName))
	}

	if inferenceOnly {
		return Resolved{
			Provider: provName, Model: model, Credential: cred, AuthMethod: method,
			AccountID: accountID, BaseURL: args.BaseURL, InsecureTLS: insecureTLS,
			MaxOutput: resolvedModel.MaxOutput, credentialOptional: credentialOptional,
		}, nil
	}

	if cfg.CompactionMode != "" && cfg.CompactionMode != "side" && cfg.CompactionMode != "in_place" {
		return Resolved{}, fmt.Errorf("invalid compaction_mode %q: expected side or in_place", cfg.CompactionMode)
	}
	compactionPrompt, compactionInstructions, err := resolveCompactionInstructions(ZotHome(), args.AppendCompactionPrompt)
	if err != nil {
		return Resolved{}, err
	}

	sandbox := tools.NewSandbox(args.CWD)
	if err := sandbox.DenyPaths(args.deniedPaths); err != nil {
		return Resolved{}, err
	}
	if cfg.JailByDefault != nil && *cfg.JailByDefault {
		sandbox.Lock()
	}
	if args.PermissionSet != nil {
		sandbox.SetPermissions(args.PermissionSet)
	}
	reg := buildConfiguredToolRegistry(args, args.CWD, sandbox, cfg, runtime.GOOS)
	if !args.NoTools && provName == "openrouter" && !isOpenRouterPresetModel(model) && OpenRouterServerToolsEnabled() {
		reg = withOpenRouterServerTools(reg)
	}

	docsDir, _ := zotdocs.EnsureInstalled(ZotHome())

	// Skill discovery: scan project + global locations + built-in
	// skills shipped with the binary. If any are found, register
	// the on-demand `skill` loader tool plus a system-prompt
	// manifest so the model knows what's available.
	//
	// --no-skill bypasses the entire mechanism: no manifest in the
	// system prompt, no `skill` tool in the registry. Useful for a
	// clean-room run with zero extra context biasing the model.
	var (
		discovered       []*skills.Skill
		skillTool        *skills.Tool
		skillAddendum    string
		skillDiagnostics []string
	)
	if !args.NoSkill {
		homeDir, _ := os.UserHomeDir()
		var sources []skills.Source
		if args.WithSkills {
			for _, loc := range skills.SearchSources(ZotHome(), args.CWD, homeDir) {
				sources = append(sources, loc)
			}
		}
		if !args.NoExt || len(args.Exts) > 0 {
			extSources, errs := extensions.PlanSkillSources(ZotHome(), args.CWD, args.Exts, !args.NoExt)
			sources = append(extSources, sources...)
			for _, err := range errs {
				skillDiagnostics = append(skillDiagnostics, err.Error())
			}
		}
		var errs []error
		discovered, errs = skills.DiscoverSourcesExcluding(sources, true, resolveSkillExcludes(cfg.SkillExclude, args.CWD, homeDir))
		for _, err := range errs {
			skillDiagnostics = append(skillDiagnostics, err.Error())
		}
		if len(discovered) > 0 {
			skillTool = skills.NewTool(discovered)
			reg[skillTool.Name()] = skillTool
			skillAddendum = skills.SystemPromptAddendum(discovered)
		}
	}
	_ = skillTool

	summaries := toolSummaries(reg, args)

	var contextFiles []ContextFile
	if !args.NoContextFiles {
		contextFiles = loadAgentsContext(args.CWD, ZotHome())
	}
	append_ := append([]string(nil), args.AppendSystemPrompt...)
	if agentsAddendum := formatAgentsContext(contextFiles); agentsAddendum != "" {
		append_ = append(append_, agentsAddendum)
	}
	if skillAddendum != "" {
		append_ = append(append_, skillAddendum)
	}
	if AutoSwarmEnabled() {
		append_ = append(append_, AutoSwarmSystemAddendum)
	}

	// Custom system prompt resolution order:
	//   1. --system-prompt flag (highest priority; ad-hoc per run)
	//   2. $ZOT_HOME/SYSTEM.md (persistent user override)
	//   3. built-in default (defaultIdentity + defaultGuidelines)
	custom := args.SystemPrompt
	customSet := args.SystemPromptSet || custom != ""
	if !customSet {
		custom = readUserSystemPrompt(ZotHome())
		customSet = custom != ""
	}

	sys := BuildSystemPrompt(SystemPromptOpts{
		CWD:        args.CWD,
		Tools:      summaries,
		Custom:     custom,
		CustomSet:  customSet,
		Append:     append_,
		ZotDocsDir: docsDir,
	})

	reasoning := provider.NormalizeReasoning(firstNonEmpty(args.Reasoning, cfg.Reasoning))
	temperature := args.Temperature
	if temperature == nil {
		temperature = cfg.Temperature
	}

	max := args.MaxSteps // 0 = unlimited
	if tool, ok := reg["codemode"].(*codemode.Tool); ok {
		tool.Models = newCodemodeModelCaller(provName, cred, args.BaseURL)
	}

	return Resolved{
		Provider:               provName,
		Model:                  model,
		Credential:             cred,
		AuthMethod:             method,
		AccountID:              accountID,
		BaseURL:                args.BaseURL,
		InsecureTLS:            insecureTLS,
		CWD:                    args.CWD,
		Reasoning:              reasoning,
		Temperature:            temperature,
		ToolRegistry:           reg,
		ToolSummary:            summaries,
		SystemPrompt:           sys,
		CompactionPrompt:       compactionPrompt,
		CompactionInstructions: compactionInstructions,
		CompactionMode:         cfg.CompactionMode,
		MaxSteps:               max,
		MaxOutput:              resolvedModel.MaxOutput,
		Sandbox:                sandbox,
		SkillTool:              skillTool,
		SkillDiagnostics:       skillDiagnostics,
		ContextFiles:           contextFiles,
		credentialOptional:     credentialOptional,
		openRouterServerTools:  !args.NoTools && OpenRouterServerToolsEnabled(),
		systemAppend:           append_,
		systemCustom:           custom,
		systemCustomSet:        customSet,
		toolDescriptions:       descMapFromSummaries(summaries),
	}, nil
}

// readUserSystemPrompt looks for $ZOT_HOME/SYSTEM.md and returns its
// trimmed contents, or "" when the file is missing / unreadable /
// empty. Errors are intentionally swallowed: the file is optional,
// and any failure to read it should fall back to the built-in
// default system prompt rather than crash the run.
func readUserSystemPrompt(zotHome string) string {
	if zotHome == "" {
		return ""
	}
	path := filepath.Join(zotHome, "SYSTEM.md")
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

// loadAgentsContext loads optional AGENTS.md instruction files. No
// default file is created or required: zot only includes files that
// already exist. Global instructions ($ZOT_HOME/AGENTS.md) come first,
// followed by project instructions from the filesystem root down to cwd.
func loadAgentsContext(cwd, zotHome string) []ContextFile {
	var files []ContextFile
	seen := map[string]bool{}
	add := func(path string) {
		if path == "" {
			return
		}
		abs, err := filepath.Abs(path)
		if err == nil {
			path = abs
		}
		if seen[path] {
			return
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return
		}
		content := strings.TrimSpace(string(raw))
		if content == "" {
			return
		}
		seen[path] = true
		files = append(files, ContextFile{Path: path, Content: content})
	}
	addFirstFromDir := func(dir string) {
		if dir == "" {
			return
		}
		for _, name := range []string{"AGENTS.md", "AGENTS.MD"} {
			path := filepath.Join(dir, name)
			if _, err := os.Stat(path); err == nil {
				add(path)
				return
			}
		}
	}

	addFirstFromDir(zotHome)

	if cwd != "" {
		abs, err := filepath.Abs(cwd)
		if err == nil {
			cwd = abs
		}
		var dirs []string
		for dir := filepath.Clean(cwd); ; dir = filepath.Dir(dir) {
			dirs = append(dirs, dir)
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
		}
		for i := len(dirs) - 1; i >= 0; i-- {
			addFirstFromDir(dirs[i])
		}
	}

	return files
}

func formatAgentsContext(files []ContextFile) string {
	if len(files) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Project context instructions loaded from AGENTS.md files. Follow them when working in this repository. Later files are more specific and may override earlier ones.\n")
	for _, f := range files {
		fmt.Fprintf(&sb, "\n## %s\n\n%s\n", f.Path, f.Content)
	}
	return strings.TrimSpace(sb.String())
}

// descMapFromSummaries indexes the human-readable descriptions for
// the renderToolsSection rebuild path.
func descMapFromSummaries(summaries []ToolSummary) map[string]string {
	out := make(map[string]string, len(summaries))
	for _, s := range summaries {
		out[s.Name] = s.Description
	}
	return out
}

// NewClient returns a provider.Client for r, choosing the auth mode
// based on r.AuthMethod. Panics if no credential or usable keyless
// endpoint is present; callers must check HasCredential() first.
func (r Resolved) NewClient() provider.Client {
	if !r.HasCredential() {
		panic("NewClient called without credential or keyless endpoint; check HasCredential first")
	}
	wrap := r.withHTTPClient
	switch r.Provider {
	case "ollama":
		return wrap(provider.NewOpenAI(r.Credential, r.BaseURL))
	case provider.LlamaCPPProviderID, provider.LMStudioProviderID:
		credential := r.Credential
		if credential == "local" {
			credential = ""
		}
		return wrap(provider.NewOpenAI(credential, r.BaseURL))
	case "kimi":
		// kimi-coding speaks anthropic-messages on api.kimi.com/coding.
		// Subscription OAuth (refreshed) wraps the same Anthropic-shaped client.
		inner := wrap(provider.NewKimiCodingWithHeaders(r.Credential, r.BaseURL, kimiCodeHeaders()))
		if r.AuthMethod == "oauth" {
			return r.wrapWithRefresh(inner)
		}
		return inner
	case "moonshotai":
		return wrap(provider.NewMoonshot(r.Credential, r.BaseURL))
	case "moonshotai-cn":
		return wrap(provider.NewMoonshotCN(r.Credential, r.BaseURL))
	case provider.QwenTokenPlanID, provider.QwenTokenPlanCNID, provider.QwenTokenPlanIndividualID, provider.QwenTokenPlanIndividualCNID:
		return wrap(provider.NewQwenTokenPlan(r.Provider, r.Credential, r.BaseURL))
	case "deepseek":
		return wrap(provider.NewDeepSeek(r.Credential, r.BaseURL))
	case "openai":
		return provider.NewModelRouter("openai",
			wrap(provider.NewOpenAI(r.Credential, r.BaseURL)),
			map[string]provider.Client{
				provider.APIResponses: wrap(provider.NewOpenAIResponsesNamed(r.Credential, r.BaseURL, "openai")),
			})
	case "openai-codex":
		inner := wrap(provider.NewOpenAICodex(r.Credential, r.AccountID, r.BaseURL))
		return r.wrapWithRefresh(inner)
	case "openai-responses":
		// Public OpenAI Responses API (api.openai.com/v1/responses) via
		// API key. Separate provider from `openai` (Chat Completions) and
		// from `openai-codex` (ChatGPT subscription OAuth).
		return wrap(provider.NewOpenAIResponses(r.Credential, r.BaseURL))
	case "google":
		return wrap(provider.NewGemini(r.Credential, r.BaseURL))
	case "cerebras":
		return wrap(provider.NewCerebras(r.Credential, r.BaseURL))
	case "groq":
		return wrap(provider.NewGroq(r.Credential, r.BaseURL))
	case "xai":
		inner := r.newXAIClient(r.Credential)
		if r.AuthMethod == "oauth" {
			return r.wrapWithRefresh(inner)
		}
		return inner
	case "together":
		return wrap(provider.NewTogether(r.Credential, r.BaseURL))
	case "huggingface":
		return wrap(provider.NewHuggingFace(r.Credential, r.BaseURL))
	case "openrouter":
		return wrap(provider.NewOpenRouter(r.Credential, r.BaseURL))
	case "gondola":
		return wrap(provider.NewGondola(r.Credential, r.BaseURL))
	case "yolo-auto":
		return wrap(provider.NewYoloAuto(r.Credential, r.BaseURL))
	case "cheaperinference":
		return wrap(provider.NewCheaperInference(r.Credential, r.BaseURL))
	case "opper":
		return wrap(provider.NewOpper(r.Credential, r.BaseURL))
	case "runcrate":
		return wrap(provider.NewRuncrate(r.Credential, r.BaseURL))
	case "cloudgpu":
		return wrap(provider.NewCloudGPU(r.Credential, r.BaseURL))
	case "martllm":
		return wrap(provider.NewMartLLM(r.Credential, r.BaseURL))
	case "impact-relay":
		return wrap(provider.NewImpactRelay(r.Credential, r.BaseURL))
	case "atlascloud":
		return wrap(provider.NewAtlasCloud(r.Credential, r.BaseURL))
	case "atlara":
		return wrap(provider.NewAtlara(r.Credential, r.BaseURL))
	case "quicksilverpro":
		return wrap(provider.NewQuickSilverPro(r.Credential, r.BaseURL))
	case "zai":
		return wrap(provider.NewZAI(r.Credential, r.BaseURL))
	case "xiaomi":
		return wrap(provider.NewXiaomi(r.Credential, r.BaseURL))
	case "xiaomi-token-plan-ams":
		return wrap(provider.NewXiaomiTokenPlan("ams", r.Credential, r.BaseURL))
	case "xiaomi-token-plan-cn":
		return wrap(provider.NewXiaomiTokenPlan("cn", r.Credential, r.BaseURL))
	case "xiaomi-token-plan-sgp":
		return wrap(provider.NewXiaomiTokenPlan("sgp", r.Credential, r.BaseURL))
	case "opencode":
		return wrap(provider.NewOpenCode(r.Credential, r.BaseURL))
	case "opencode-go":
		return wrap(provider.NewOpenCodeGo(r.Credential, r.BaseURL))
	case "minimax":
		return wrap(provider.NewMinimaxAnthropic(r.Credential, r.BaseURL))
	case "minimax-cn":
		return wrap(provider.NewMinimaxCNAnthropic(r.Credential, r.BaseURL))
	case "fireworks":
		return wrap(provider.NewFireworksAnthropic(r.Credential, r.BaseURL))
	case "vercel-ai-gateway":
		return wrap(provider.NewVercelGatewayAnthropic(r.Credential, r.BaseURL))
	case "mistral":
		return wrap(provider.NewMistral(r.Credential, r.BaseURL))
	case "amazon-bedrock":
		return wrap(provider.NewBedrock(r.Credential, r.BaseURL))
	case "google-vertex":
		return wrap(provider.NewGoogleVertex(r.Credential, r.BaseURL))
	case "azure-openai-responses":
		return wrap(provider.NewAzureOpenAIResponses(r.Credential, r.BaseURL))
	case "github-copilot":
		return wrap(provider.NewGithubCopilot(r.Credential, r.BaseURL))
	case "cloudflare-workers-ai":
		return wrap(provider.NewCloudflareWorkersAI(r.Credential, r.BaseURL))
	case "cloudflare-ai-gateway":
		return wrap(provider.NewCloudflareAIGateway(r.Credential, r.BaseURL))
	default:
		// Custom providers: choose wire format from the models.json api field.
		if cfg, ok := provider.CustomProviders()[r.Provider]; ok {
			switch cfg.API {
			case provider.APIResponses:
				return wrap(provider.NewOpenAIResponsesNamed(r.Credential, r.BaseURL, r.Provider))
			case "anthropic":
				return wrap(provider.NewAnthropicCompat(r.Provider, r.Credential, r.BaseURL))
			case "google":
				return wrap(provider.NewGeminiNamed(r.Provider, r.Credential, r.BaseURL))
			default: // "openai"
				return wrap(provider.NewOpenAICompat(r.Provider, r.Credential, r.BaseURL, ""))
			}
		}
		if r.AuthMethod == "oauth" {
			inner := wrap(provider.NewAnthropicOAuth(r.Credential, r.BaseURL))
			return r.wrapWithRefresh(inner)
		}
		return wrap(provider.NewAnthropic(r.Credential, r.BaseURL))
	}
}

func (r Resolved) withHTTPClient(c provider.Client) provider.Client {
	if !r.InsecureTLS {
		return c
	}
	return provider.WithHTTPClient(c, provider.NewHTTPClient(true))
}

func (r Resolved) newXAIClient(token string) provider.Client {
	return provider.NewModelRouter("xai",
		r.withHTTPClient(provider.NewXAI(token, r.BaseURL)),
		map[string]provider.Client{
			provider.APIResponses: r.withHTTPClient(provider.NewOpenAIResponsesNamed(token, r.BaseURL, "xai")),
		})
}

// wrapWithRefresh wraps an OAuth client so the access token is
// refreshed automatically before each API call. Without this, long
// sessions (hours) silently fail when the 1-hour token expires.
func (r Resolved) wrapWithRefresh(inner provider.Client) provider.Client {
	provName := r.Provider
	tokenProvider := provName
	if provName == "openai-codex" {
		tokenProvider = "openai"
	}
	baseURL := r.BaseURL
	accountID := r.AccountID

	refreshFn := func(ctx context.Context) (string, error) {
		tok, err := refreshIfExpired(tokenProvider, loadOAuthToken(tokenProvider))
		if err != nil {
			return "", err
		}
		return tok.AccessToken, nil
	}

	factory := func(token string) provider.Client {
		switch provName {
		case "openai-codex":
			return r.withHTTPClient(provider.NewOpenAICodex(token, accountID, baseURL))
		case "kimi":
			// anthropic-messages on api.kimi.com/coding.
			return r.withHTTPClient(provider.NewKimiCodingWithHeaders(token, baseURL, kimiCodeHeaders()))
		case "xai":
			return r.newXAIClient(token)
		default:
			return r.withHTTPClient(provider.NewAnthropicOAuth(token, baseURL))
		}
	}

	return provider.NewRefreshingClient(inner, refreshFn, factory)
}

// UseSandbox replaces the sandbox pointer that every tool in r's
// registry references. Used to keep the /jail state stable across
// agent rebuilds (e.g. /login, /model switching providers).
func (r *Resolved) UseSandbox(s *tools.Sandbox) {
	if s == nil || r == nil {
		return
	}
	if r.Sandbox != nil && r.Sandbox.Permissions != nil {
		s.Permissions = r.Sandbox.Permissions
	}
	r.Sandbox = s
	for name, t := range r.ToolRegistry {
		switch v := t.(type) {
		case *tools.ReadTool:
			v.Sandbox = s
		case *tools.WriteTool:
			v.Sandbox = s
		case *tools.EditTool:
			v.Sandbox = s
		case *tools.BashTool:
			v.Sandbox = s
		case *tools.PowerShellTool:
			v.Sandbox = s
		case *tools.GlobTool:
			v.Sandbox = s
		}
		_ = name
	}
}

// NewAgent constructs a core.Agent from r. Requires a credential.
func (r Resolved) NewAgent() *core.Agent {
	a := core.NewAgent(r.NewClient(), r.Model, r.SystemPrompt, r.ToolRegistry)
	a.MaxSteps = r.MaxSteps
	a.MaxTokens = r.MaxOutput
	a.Reasoning = r.Reasoning
	a.Temperature = r.Temperature
	a.CompactionPrompt = r.CompactionPrompt
	a.CompactionInstructions = r.CompactionInstructions
	a.CompactionMode = r.CompactionMode
	if hasOpenRouterServerTools(r.ToolRegistry) {
		a.MaxToolCalls = openRouterServerToolCallLimit()
	}
	return a
}

// openRouterServerToolCallLimit returns the configured call limit from
// config.json, falling back to the built-in default (4).
func openRouterServerToolCallLimit() int {
	cfg, err := LoadConfig()
	if err != nil {
		return tools.OpenRouterServerToolCallLimit
	}
	if cfg.OpenRouterServerToolCallLimit != nil && *cfg.OpenRouterServerToolCallLimit > 0 {
		return *cfg.OpenRouterServerToolCallLimit
	}
	return tools.OpenRouterServerToolCallLimit
}

// OpenRouterServerToolsEnabled reports the persisted preference.
// nil/missing and unreadable configuration fail closed to disabled.
func OpenRouterServerToolsEnabled() bool {
	cfg, err := LoadConfig()
	if err != nil {
		return false
	}
	return cfg.OpenRouterServerToolsEnabled != nil && *cfg.OpenRouterServerToolsEnabled
}

func isOpenRouterPresetModel(model string) bool {
	return strings.Contains(strings.ToLower(model), "@preset/")
}

func hasOpenRouterServerTools(reg core.Registry) bool {
	for name := range reg {
		if tools.IsOpenRouterServerTool(name) {
			return true
		}
	}
	return false
}

func withOpenRouterServerTools(reg core.Registry) core.Registry {
	out := core.Registry{}
	for name, t := range reg {
		out[name] = t
	}
	for _, t := range tools.OpenRouterServerTools() {
		out[t.Name()] = t
	}
	return out
}

func buildConfiguredToolRegistry(args Args, cwd string, sandbox *tools.Sandbox, cfg Config, goos string) core.Registry {
	reg := buildToolRegistry(args, cwd, sandbox)
	if bash, ok := reg["bash"].(*tools.BashTool); ok {
		bash.Shell = append([]string(nil), cfg.Shell...)
		bash.TimeoutSeconds = cfg.ShellTimeoutSeconds
	}
	if goos == "windows" && !args.NoTools && len(args.Tools) == 0 && cfg.PowerShellEnabled != nil && *cfg.PowerShellEnabled {
		reg["powershell"] = &tools.PowerShellTool{CWD: cwd, Sandbox: sandbox}
	}
	if powershell, ok := reg["powershell"].(*tools.PowerShellTool); ok {
		powershell.TimeoutSeconds = cfg.ShellTimeoutSeconds
	}
	settings := cfg.Codemode
	if args.CodemodeSettings != nil {
		settings = args.CodemodeSettings
	}
	if !args.NoTools && settings != nil && settings.Enabled && len(args.Tools) == 0 {
		reg["codemode"] = &codemode.Tool{}
	}
	if tool, ok := reg["codemode"].(*codemode.Tool); ok {
		if settings != nil {
			tool.Mode, tool.InlineBudget = settings.Mode, settings.InlineBudget
		}
		if args.CodemodeMode != "" {
			tool.Mode = args.CodemodeMode
		}
	}
	return reg
}

func buildToolRegistry(args Args, cwd string, sandbox *tools.Sandbox) core.Registry {
	if args.NoTools {
		return core.Registry{}
	}
	all := map[string]core.Tool{
		"read":  &tools.ReadTool{CWD: cwd, Sandbox: sandbox},
		"write": &tools.WriteTool{CWD: cwd, Sandbox: sandbox},
		"edit":  &tools.EditTool{CWD: cwd, Sandbox: sandbox},
		"bash":  &tools.BashTool{CWD: cwd, Sandbox: sandbox, StartupFile: filepath.Join(ZotHome(), ".bashrc")},
		"glob":  &tools.GlobTool{CWD: cwd, Sandbox: sandbox},
	}
	reg := core.Registry{}
	if len(args.Tools) == 0 {
		for _, t := range all {
			reg[t.Name()] = t
		}
		if args.Codemode {
			reg["codemode"] = &codemode.Tool{Mode: args.CodemodeMode}
		}
		return reg
	}
	// Optional tools are explicitly selected, never added to the default set.
	all["powershell"] = &tools.PowerShellTool{CWD: cwd, Sandbox: sandbox}
	all["codemode"] = &codemode.Tool{}
	for _, name := range args.Tools {
		if t, ok := all[name]; ok {
			reg[name] = t
		}
	}
	if args.Codemode {
		reg["codemode"] = &codemode.Tool{Mode: args.CodemodeMode}
	}
	return reg
}

func toolSummaries(reg core.Registry, args Args) []ToolSummary {
	order := []string{"read", "write", "edit", "bash", "powershell", "glob", "codemode"}
	var out []ToolSummary
	for _, name := range order {
		if t, ok := reg[name]; ok {
			summary := ToolSummary{Name: t.Name(), Description: t.Description()}
			if bash, ok := t.(*tools.BashTool); ok {
				summary.ConfiguredShell = len(bash.Shell) > 0
			}
			out = append(out, summary)
		}
	}
	return out
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func kimiCodeHeaders() map[string]string {
	host, _ := os.Hostname()
	if host == "" {
		host = "unknown"
	}
	deviceID := ""
	if home, err := os.UserHomeDir(); err == nil {
		if b, err := os.ReadFile(filepath.Join(home, ".kimi", "device_id")); err == nil {
			deviceID = strings.TrimSpace(string(b))
		}
	}
	if deviceID == "" {
		deviceID = "zot"
	}
	return map[string]string{
		"User-Agent":         "KimiCLI/1.41.0",
		"X-Msh-Platform":     "kimi_cli",
		"X-Msh-Version":      "1.41.0",
		"X-Msh-Device-Name":  host,
		"X-Msh-Device-Model": runtime.GOOS + "-" + runtime.GOARCH,
		"X-Msh-Os-Version":   runtime.GOOS,
		"X-Msh-Device-Id":    deviceID,
	}
}

func envVarName(providerID string) string {
	switch providerID {
	case "openai", "openai-codex", "openai-responses":
		return "OPENAI"
	case "kimi":
		return "KIMI"
	case "deepseek":
		return "DEEPSEEK"
	case "google":
		return "GEMINI"
	case "ollama":
		return "OLLAMA"
	case "llama.cpp":
		return "LLAMA"
	case "moonshotai", "moonshotai-cn":
		return "MOONSHOT"
	case provider.QwenTokenPlanID, provider.QwenTokenPlanCNID, provider.QwenTokenPlanIndividualID, provider.QwenTokenPlanIndividualCNID:
		key, _ := provider.QwenTokenPlanEnvKeys(providerID)
		return strings.TrimSuffix(key, "_API_KEY")
	case "groq":
		return "GROQ"
	case "xai":
		return "XAI"
	case "cerebras":
		return "CEREBRAS"
	case "together":
		return "TOGETHER"
	case "huggingface":
		return "HF"
	case "openrouter":
		return "OPENROUTER"
	case "gondola":
		return "GONDOLA"
	case "yolo-auto":
		return "YOLO_AUTO"
	case "cheaperinference":
		return "CHEAPER_INFERENCE"
	case "opper":
		return "OPPER"
	case "runcrate":
		return "RUNCRATE"
	case "cloudgpu":
		return "CLOUDGPU"
	case "martllm":
		return "MARTLLM"
	case "impact-relay":
		return "IMPACT_RELAY"
	case "atlascloud":
		return "ATLASCLOUD"
	case "atlara":
		return "ATLARA"
	case "quicksilverpro":
		return "QUICKSILVERPRO"
	case "mistral":
		return "MISTRAL"
	case "zai":
		return "ZAI"
	case "xiaomi":
		return "XIAOMI"
	case "xiaomi-token-plan-ams":
		return "XIAOMI_TOKEN_PLAN_AMS"
	case "xiaomi-token-plan-cn":
		return "XIAOMI_TOKEN_PLAN_CN"
	case "xiaomi-token-plan-sgp":
		return "XIAOMI_TOKEN_PLAN_SGP"
	case "minimax":
		return "MINIMAX"
	case "minimax-cn":
		return "MINIMAX_CN"
	case "fireworks":
		return "FIREWORKS"
	case "vercel-ai-gateway":
		return "AI_GATEWAY"
	case "opencode", "opencode-go":
		return "OPENCODE"
	case "github-copilot":
		return "COPILOT_GITHUB_TOKEN"
	case "cloudflare-workers-ai", "cloudflare-ai-gateway":
		return "CLOUDFLARE"
	case "amazon-bedrock":
		return "AWS"
	case "google-vertex":
		return "GOOGLE_CLOUD"
	case "azure-openai-responses":
		return "AZURE_OPENAI"
	default:
		return "ANTHROPIC"
	}
}
