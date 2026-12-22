package provider

import (
	"fmt"
	"maps"
	"strings"
	"sync"
)

// Model describes a single LLM we know about.
type Model struct {
	Provider          string // "anthropic" | "openai"
	ID                string // API id
	DisplayName       string
	API               string   // wire API override for providers that support multiple protocols
	Input             []string // advertised input modalities, when supplied by model metadata
	ContextWindow     int
	MaxOutput         int
	Reasoning         bool              // supports reasoning
	ReasoningLevelMap map[string]string // optional level overrides; empty values remove a level
	// SupportsOpenAIGrammarTools overrides native grammar capability detection.
	SupportsOpenAIGrammarTools *bool

	// AdaptiveThinking marks Anthropic models that only support the
	// adaptive thinking mode (Opus 4.7+). These reject explicit
	// thinking budgets (thinking:{type:"enabled",budget_tokens:N} -> 400)
	// and also reject non-default sampling params (temperature/top_p/
	// top_k). The Anthropic client sends thinking:{type:"adaptive"} plus
	// output_config.effort and omits temperature for these models.
	AdaptiveThinking bool

	// AdaptiveThinkingCompat marks Anthropic-compatible models that require
	// thinking:{type:"adaptive"} but still accept sampling parameters and do
	// not support Anthropic's output_config.effort extension.
	AdaptiveThinkingCompat bool

	// Prices are USD per 1M tokens. Price*Above fields apply to all token
	// classes when the total prompt size exceeds PriceTierInputTokens.
	PriceInput           float64
	PriceOutput          float64
	PriceCacheRead       float64
	PriceCacheWrite      float64
	PriceTierInputTokens int
	PriceInputAbove      float64
	PriceOutputAbove     float64
	PriceCacheReadAbove  float64
	PriceCacheWriteAbove float64

	// Speculative marks models whose ids are known from the upstream
	// vendor's CLI but not yet live on their public API. They'll 404
	// today but start working the moment the provider flips the switch.
	Speculative bool

	// BaseURL overrides the provider's default API endpoint for this
	// model. Optional; when empty the provider's default (or the
	// --base-url flag) is used. Useful for local models served by
	// ollama, vLLM, LM Studio, etc.
	BaseURL string

	// Source is where this model entry came from: "catalog" (baked in),
	// "live" (discovered via /v1/models), or "cache" (loaded from the
	// on-disk cache). Informational.
	Source string
}

// SupportsVision reports whether advertised input modalities include images.
// A nil result means the model has no input capability metadata.
func (m Model) SupportsVision() *bool {
	if len(m.Input) == 0 {
		return nil
	}
	vision := false
	for _, input := range m.Input {
		if strings.EqualFold(input, "image") {
			vision = true
			break
		}
	}
	return &vision
}

// DefaultModel is used when the user does not specify one.
// Keep the choice explicit rather than depending on catalog order.
var DefaultModel = Model{
	Provider: "anthropic", ID: "claude-sonnet-5-5", DisplayName: "Claude Sonnet 5.5",
	ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
	PriceInput: 2, PriceOutput: 10, PriceCacheRead: 0.2, PriceCacheWrite: 2.5,
}

// Catalog is the hardcoded, read-only list of supported models.
// Prices are USD per 1M tokens. The list is curated to what zot's
// clients (Anthropic Messages + OpenAI Chat Completions) can actually
// talk to; models that are only reachable through the OpenAI Responses
// API (o1-pro, o3-pro, gpt-5-pro) are omitted.
var Catalog = []Model{
	DefaultModel,
	// ---- Anthropic / Claude 4.x ----
	{
		Provider: "anthropic", ID: "claude-sonnet-4-5", DisplayName: "Claude Sonnet 4.5 (latest)",
		ContextWindow: 200000, MaxOutput: 64000, Reasoning: true,
		PriceInput: 3, PriceOutput: 15, PriceCacheRead: 0.3, PriceCacheWrite: 3.75,
	},
	{
		Provider: "anthropic", ID: "claude-haiku-4-5", DisplayName: "Claude Haiku 4.5 (latest)",
		ContextWindow: 200000, MaxOutput: 64000, Reasoning: true,
		PriceInput: 1, PriceOutput: 5, PriceCacheRead: 0.1, PriceCacheWrite: 1.25,
	},

	// ---- DeepSeek ----
	// The current public DeepSeek API exposes the V4 family on
	// api.deepseek.com/v1. Pro is the flagship reasoning model;
	// Flash is the cheaper/faster sibling. Both accept image inputs
	// (multimodal parts: image_url) in addition to text.
	{
		Provider: "deepseek", ID: "deepseek-v4-pro", DisplayName: "DeepSeek V4 Pro",
		ContextWindow: 1000000, MaxOutput: 384000, Reasoning: true,
		PriceInput: 0.435, PriceOutput: 0.87, PriceCacheRead: 0.003625,
		BaseURL: "https://api.deepseek.com",
	},
	{
		Provider: "deepseek", ID: "deepseek-v4-flash", DisplayName: "DeepSeek V4 Flash",
		ContextWindow: 1000000, MaxOutput: 384000, Reasoning: true,
		PriceInput: 0.14, PriceOutput: 0.28, PriceCacheRead: 0.0028,
		BaseURL: "https://api.deepseek.com",
	},

	// ---- Kimi / Kimi Code ----
	// Anthropic-messages on https://api.kimi.com/coding (no /v1 suffix;
	// the Anthropic client appends /v1/messages itself).
	{
		Provider: "kimi", ID: "kimi-for-coding", DisplayName: "Kimi For Coding",
		ContextWindow: 262144, MaxOutput: 32768, Reasoning: true,
		PriceInput: 0, PriceOutput: 0, PriceCacheRead: 0,
		BaseURL: "https://api.kimi.com/coding",
	},

	// ---- OpenAI / GPT-5 family ----
	{
		Provider: "openai", ID: "gpt-5", DisplayName: "GPT-5",
		ContextWindow: 400000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 1.25, PriceOutput: 10, PriceCacheRead: 0.125,
	},
	{
		Provider: "openai", ID: "gpt-5-mini", DisplayName: "GPT-5 Mini",
		ContextWindow: 400000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.25, PriceOutput: 2, PriceCacheRead: 0.025,
	},
	{
		Provider: "openai", ID: "gpt-5-nano", DisplayName: "GPT-5 Nano",
		ContextWindow: 400000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.05, PriceOutput: 0.4, PriceCacheRead: 0.005,
	},

	// ---- OpenAI / GPT-4.1 family ----
	{
		Provider: "openai", ID: "gpt-4.1", DisplayName: "GPT-4.1",
		ContextWindow: 1047576, MaxOutput: 32768, Reasoning: false,
		PriceInput: 2, PriceOutput: 8, PriceCacheRead: 0.5,
	},
	{
		Provider: "openai", ID: "gpt-4.1-mini", DisplayName: "GPT-4.1 mini",
		ContextWindow: 1047576, MaxOutput: 32768, Reasoning: false,
		PriceInput: 0.4, PriceOutput: 1.6, PriceCacheRead: 0.1,
	},
	{
		Provider: "openai", ID: "gpt-4.1-nano", DisplayName: "GPT-4.1 nano",
		ContextWindow: 1047576, MaxOutput: 32768, Reasoning: false,
		PriceInput: 0.1, PriceOutput: 0.4, PriceCacheRead: 0.03,
	},

	// ---- OpenAI / GPT-4o family ----
	{
		Provider: "openai", ID: "gpt-4o", DisplayName: "GPT-4o",
		ContextWindow: 128000, MaxOutput: 16384, Reasoning: false,
		PriceInput: 2.5, PriceOutput: 10, PriceCacheRead: 1.25,
	},
	{
		Provider: "openai", ID: "gpt-4o-mini", DisplayName: "GPT-4o mini",
		ContextWindow: 128000, MaxOutput: 16384, Reasoning: false,
		PriceInput: 0.15, PriceOutput: 0.6, PriceCacheRead: 0.08,
	},

	// ---- OpenAI / reasoning models ----
	{
		Provider: "openai", ID: "o4-mini", DisplayName: "o4-mini",
		ContextWindow: 200000, MaxOutput: 100000, Reasoning: true,
		PriceInput: 1.1, PriceOutput: 4.4, PriceCacheRead: 0.28,
	},
	{
		Provider: "openai", ID: "o3", DisplayName: "o3",
		ContextWindow: 200000, MaxOutput: 100000, Reasoning: true,
		PriceInput: 2, PriceOutput: 8, PriceCacheRead: 0.5,
	},
	{
		Provider: "openai", ID: "o3-mini", DisplayName: "o3-mini",
		ContextWindow: 200000, MaxOutput: 100000, Reasoning: true,
		PriceInput: 1.1, PriceOutput: 4.4, PriceCacheRead: 0.55,
	},
	{
		Provider: "openai", ID: "o1", DisplayName: "o1",
		ContextWindow: 200000, MaxOutput: 100000, Reasoning: true,
		PriceInput: 15, PriceOutput: 60, PriceCacheRead: 7.5,
	},

	// ---- Google / Gemini ----
	{
		Provider: "google", ID: "gemini-2.5-pro", DisplayName: "Gemini 2.5 Pro",
		ContextWindow: 1048576, MaxOutput: 65536, Reasoning: true,
		PriceInput: 1.25, PriceOutput: 10, PriceCacheRead: 0.125,
	},
	{
		Provider: "google", ID: "gemini-2.5-flash", DisplayName: "Gemini 2.5 Flash",
		ContextWindow: 1048576, MaxOutput: 65536, Reasoning: true,
		PriceInput: 0.3, PriceOutput: 2.5, PriceCacheRead: 0.03,
	},
	{
		Provider: "google", ID: "gemini-2.5-flash-lite", DisplayName: "Gemini 2.5 Flash-Lite",
		ContextWindow: 1048576, MaxOutput: 65536, Reasoning: true,
		PriceInput: 0.1, PriceOutput: 0.4, PriceCacheRead: 0.01,
	},
	{
		Provider: "google", ID: "gemini-2.0-flash", DisplayName: "Gemini 2.0 Flash",
		ContextWindow: 1048576, MaxOutput: 8192, Reasoning: false,
		PriceInput: 0.1, PriceOutput: 0.4, PriceCacheRead: 0.025,
	},
	{
		Provider: "google", ID: "gemini-2.0-flash-lite", DisplayName: "Gemini 2.0 Flash-Lite",
		ContextWindow: 1048576, MaxOutput: 8192, Reasoning: false,
		PriceInput: 0.075, PriceOutput: 0.3, PriceCacheRead: 0,
	},

	// ---- OpenRouter ----
	// Seed entry only: the default model returned by defaultModelForProvider
	// so it resolves offline. The full OpenRouter catalog is discovered live
	// (DiscoverOpenRouter) and overlays this on refresh.
	{
		Provider: "openrouter", ID: "anthropic/claude-sonnet-4.5", DisplayName: "Claude Sonnet 4.5 (OpenRouter)",
		ContextWindow: 1000000, MaxOutput: 64000, Reasoning: true,
		PriceInput: 3, PriceOutput: 15, PriceCacheRead: 0.3, PriceCacheWrite: 3.75,
		BaseURL: openrouterDefaultBaseURL,
	},
	{
		Provider: "openrouter", ID: "anthropic/claude-sonnet-5", DisplayName: "Claude Sonnet 5 (OpenRouter)",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 2, PriceOutput: 10, PriceCacheRead: 0.2, PriceCacheWrite: 2.5,
		BaseURL: openrouterDefaultBaseURL,
	},

	// ---- Gondola ----
	// Seed entries only: kimi-k3 is the default returned by
	// defaultModelForProvider so it resolves offline. Gondola is a USDC-paid
	// marketplace gateway for Venice AI inference; prices/limits pulled live
	// from https://api.gondola-ai.com/v1/models (2026-08-11).
	{
		Provider: "gondola", ID: "kimi-k3", DisplayName: "Kimi K3 (Gondola)",
		ContextWindow: 1000000, MaxOutput: 131072, Reasoning: true,
		PriceInput: 1.1475, PriceOutput: 5.7375, PriceCacheRead: 0.11475,
		BaseURL: gondolaDefaultBaseURL,
	},
	{
		Provider: "gondola", ID: "claude-opus-5", DisplayName: "Claude Opus 5 (Gondola)",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 1.836, PriceOutput: 9.18, PriceCacheRead: 0.1836, PriceCacheWrite: 2.295,
		BaseURL: gondolaDefaultBaseURL,
	},

	// ---- Yolo-Auto ----
	// Seed entries only: `qwen3.8-flash` is the free and paid default returned by
	// defaultModelForProvider so it resolves offline. Yolo-Auto is an
	// OpenAI-compatible gateway on flat-rate plans with no per-token
	// billing, so no per-token prices are listed. The limits are the
	// provider's documented conservative client settings; the full catalog,
	// including each key's plan-bounded window, comes from /v1/models
	// (DiscoverYoloAuto).
	{
		Provider: "yolo-auto", ID: "qwen3.8-flash", DisplayName: "Qwen3.8 Flash",
		ContextWindow: yoloAutoContextWindow, MaxOutput: yoloAutoMaxOutput,
		Reasoning: true,
		BaseURL:   yoloAutoDefaultBaseURL,
	},
	{
		Provider: "yolo-auto", ID: "yolo", DisplayName: "Yolo",
		ContextWindow: yoloAutoContextWindow, MaxOutput: yoloAutoMaxOutput,
		Reasoning: true,
		BaseURL:   yoloAutoDefaultBaseURL,
	},
	{
		Provider: "yolo-auto", ID: "yolo-small", DisplayName: "Yolo Small",
		ContextWindow: yoloAutoContextWindow, MaxOutput: yoloAutoMaxOutput,
		BaseURL: yoloAutoDefaultBaseURL,
	},

	// ---- Cheaper Inference ----
	// Seed entry only: gpt-5.4-mini is the default returned by
	// defaultModelForProvider so it resolves offline. Cheaper Inference is an
	// OpenAI-compatible LLM gateway; metadata and prices come from
	// https://api.cheaperinference.com/v1/models (2026-10-23).
	{
		Provider: "cheaperinference", ID: "gpt-5.4-mini", DisplayName: "GPT-5.4 Mini (Cheaper Inference)",
		ContextWindow: 400000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.4875, PriceOutput: 2.925, PriceCacheRead: 0.04875, PriceCacheWrite: 0.4875,
		BaseURL: cheaperInferenceDefaultBaseURL,
	},

	// ---- Opper ----
	// Seed entry only: claude-sonnet-4-6 is the default returned by
	// defaultModelForProvider so it resolves offline. Opper is an EU-hosted,
	// OpenAI-compatible LLM gateway, and the bare name is a pool across
	// providers. Limits are the smallest and prices the most expensive pool
	// member in https://api.opper.ai/v3/models (2026-10-28).
	{
		Provider: "opper", ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6 (Opper)",
		ContextWindow: 1000000, MaxOutput: 64000,
		PriceInput: 3.3, PriceOutput: 16.5, PriceCacheRead: 0.33, PriceCacheWrite: 4.125,
		BaseURL: opperDefaultBaseURL,
	},

	// ---- Runcrate ----
	// Seed entry only: deepseek-ai/DeepSeek-V4.1-Flash is the default returned
	// by defaultModelForProvider so it resolves offline. Runcrate is an
	// OpenAI-compatible inference API; limits and prices come from the public
	// https://api.runcrate.ai/v1/models catalog (2026-10-28).
	{
		Provider: "runcrate", ID: "deepseek-ai/DeepSeek-V4.1-Flash", DisplayName: "DeepSeek V4.1 Flash (Runcrate)",
		Input:         []string{"text", "image"},
		ContextWindow: 1048576, MaxOutput: 1048576, Reasoning: true,
		PriceInput: 0.147, PriceOutput: 0.441,
		BaseURL: runcrateDefaultBaseURL,
	},

	// ---- CloudGPU ----
	// Seed entry only: deepseek-v4-flash is the default returned by
	// defaultModelForProvider so it resolves offline. CloudGPU is an
	// OpenAI-compatible inference API. The public catalog at
	// https://cloudgpu.app/v1/models (2026-10-29) does not publish context
	// or output limits, so this entry uses the conservative window.
	{
		Provider: "cloudgpu", ID: "deepseek-v4-flash", DisplayName: "DeepSeek V4 Flash (CloudGPU)",
		Input:         []string{"text"},
		ContextWindow: 32768, MaxOutput: 4096,
		PriceInput: 0.27, PriceOutput: 1.08, PriceCacheRead: 0.027,
		BaseURL: cloudgpuDefaultBaseURL,
	},

	// ---- MartLLM ----
	// Seed entry only: deepseek/deepseek-v4-flash is the default returned by
	// defaultModelForProvider so it resolves offline. MartLLM (formerly
	// UberLLM, provider id "uberllm") is an OpenAI-compatible gateway; limits
	// and prices come from its public /v1/models catalog (2026-11-10).
	{
		Provider: "martllm", ID: "deepseek/deepseek-v4-flash", DisplayName: "DeepSeek V4 Flash (MartLLM)",
		Input:         []string{"text"},
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.06643, PriceOutput: 0.13286,
		BaseURL: martllmDefaultBaseURL,
	},

	// ---- Impact Relay ----
	// Seed entry only: qwen3.8-27b-free is the default returned by
	// defaultModelForProvider so it resolves offline. Impact Relay is an
	// OpenAI-compatible gateway; limits and prices come from the public
	// https://api.impact-relay.com/v1/models catalog (2026-12-06).
	{
		Provider: "impact-relay", ID: "qwen3.8-27b-free", DisplayName: "Qwen3.8 27B (free) (Impact Relay)",
		Input:         []string{"text", "image"},
		ContextWindow: 131072, MaxOutput: 16384, Reasoning: true,
		BaseURL: impactRelayDefaultBaseURL,
	},

	// ---- Atlas Cloud ----
	// Seed entry only: deepseek-ai/deepseek-v4-flash is the default returned
	// by defaultModelForProvider so it resolves offline. Atlas Cloud is an
	// OpenAI-compatible gateway; limits and prices come from the
	// https://api.atlascloud.ai/v1/models catalog (2026-12-07).
	{
		Provider: "atlascloud", ID: "deepseek-ai/deepseek-v4-flash", DisplayName: "DeepSeek V4 Flash (Atlas Cloud)",
		Input:         []string{"text"},
		ContextWindow: 1048576, MaxOutput: 393216, Reasoning: true,
		PriceInput: 0.14, PriceOutput: 0.28, PriceCacheRead: 0.028,
		BaseURL: atlascloudDefaultBaseURL,
	},

	// ---- Atlara ----
	// Seed entry only: DeepSeek-V4.1-Flash is the default returned by
	// defaultModelForProvider so it resolves offline. Context window and
	// prices from https://api.atlara.ai/v1/model-catalogue (2026-12-12); the
	// output limit is a conservative floor because the catalogue lists none.
	{
		Provider: "atlara", ID: "DeepSeek-V4.1-Flash", DisplayName: "DeepSeek V4.1 Flash (Atlara)",
		Input:         []string{"text", "image"},
		ContextWindow: 1000000, MaxOutput: 8192, Reasoning: true,
		PriceInput: 0.1575, PriceOutput: 0.4725,
		BaseURL: atlaraDefaultBaseURL,
	},

	// ---- Hopscotch ----
	// Seed entries only: z-ai/glm-5.3 is the default returned by
	// defaultModelForProvider so it resolves offline. Context windows and
	// output limits from https://api.hopscotchlabs.ai/v1/models (2026-12-17).
	// The list reports no reasoning flag, so requests send max_tokens and no
	// reasoning_effort.
	{
		Provider: "hopscotch", ID: "z-ai/glm-5.3", DisplayName: "GLM-5.3 (Hopscotch)",
		Input:         []string{"text"},
		ContextWindow: 1000000, MaxOutput: 128000,
		BaseURL: hopscotchDefaultBaseURL,
	},
	{
		Provider: "hopscotch", ID: "anthropic/claude-sonnet-5-5", DisplayName: "Claude Sonnet 5.5 (Hopscotch)",
		Input:         []string{"text", "image"},
		ContextWindow: 1000000, MaxOutput: 128000,
		BaseURL: hopscotchDefaultBaseURL,
	},

	// ---- Anthropic / newer families ----
	{
		Provider: "anthropic", ID: "claude-haiku-5-5", DisplayName: "Claude Haiku 5.5",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 0.1, PriceOutput: 0.5, PriceCacheRead: 0.01, PriceCacheWrite: 0.125,
		PriceTierInputTokens: 100000,
		PriceInputAbove:      0.5, PriceOutputAbove: 2.5, PriceCacheReadAbove: 0.05, PriceCacheWriteAbove: 0.625,
	},
	{
		Provider: "anthropic", ID: "claude-opus-4-5", DisplayName: "Claude Opus 4.5 (latest)",
		ContextWindow: 200000, MaxOutput: 64000, Reasoning: true,
		PriceInput: 5, PriceOutput: 25, PriceCacheRead: 0.5, PriceCacheWrite: 6.25,
		Speculative: true,
	},
	{
		Provider: "anthropic", ID: "claude-opus-4-6", DisplayName: "Claude Opus 4.6",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 5, PriceOutput: 25, PriceCacheRead: 0.5, PriceCacheWrite: 6.25,
		Speculative: true,
	},
	{
		Provider: "anthropic", ID: "claude-opus-4-7", DisplayName: "Claude Opus 4.7",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 5, PriceOutput: 25, PriceCacheRead: 0.5, PriceCacheWrite: 6.25,
		Speculative: true,
	},
	{
		Provider: "anthropic", ID: "claude-opus-4-8", DisplayName: "Claude Opus 4.8",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 5, PriceOutput: 25, PriceCacheRead: 0.5, PriceCacheWrite: 6.25,
		Speculative: true,
	},
	{
		Provider: "anthropic", ID: "claude-opus-5", DisplayName: "Claude Opus 5",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 5, PriceOutput: 25, PriceCacheRead: 0.5, PriceCacheWrite: 6.25,
	},
	{
		Provider: "anthropic", ID: "claude-opus-5-5", DisplayName: "Claude Opus 5.5",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 4, PriceOutput: 20, PriceCacheRead: 0.2, PriceCacheWrite: 5,
	},
	{
		Provider: "anthropic", ID: "claude-opus-5-6", DisplayName: "Claude Opus 5.6",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		Input:      []string{"text", "image"},
		PriceInput: 4, PriceOutput: 20, PriceCacheRead: 0.2, PriceCacheWrite: 5,
	},
	{
		Provider: "anthropic", ID: "claude-sonnet-4-6", DisplayName: "Claude Sonnet 4.6",
		ContextWindow: 1000000, MaxOutput: 64000, Reasoning: true,
		PriceInput: 3, PriceOutput: 15, PriceCacheRead: 0.3, PriceCacheWrite: 3.75,
		Speculative: true,
	},
	{
		Provider: "anthropic", ID: "claude-sonnet-5", DisplayName: "Claude Sonnet 5",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 2, PriceOutput: 10, PriceCacheRead: 0.2, PriceCacheWrite: 2.5,
	},
	{
		Provider: "anthropic", ID: "claude-sonnet-5-6", DisplayName: "Claude Sonnet 5.6",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		Input:      []string{"text", "image"},
		PriceInput: 2, PriceOutput: 10, PriceCacheRead: 0.1, PriceCacheWrite: 2.5,
	},
	{
		Provider: "anthropic", ID: "claude-fable-5", DisplayName: "Claude Fable 5",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 10, PriceOutput: 50, PriceCacheRead: 1, PriceCacheWrite: 12.5,
	},
	{
		Provider: "anthropic", ID: "claude-fable-5-1", DisplayName: "Claude Fable 5.1",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		PriceInput: 10, PriceOutput: 50, PriceCacheRead: 0.25, PriceCacheWrite: 12.5,
	},

	{
		Provider: "anthropic", ID: "claude-fable-5-2", DisplayName: "Claude Fable 5.2",
		ContextWindow: 1000000, MaxOutput: 128000, Reasoning: true, AdaptiveThinking: true,
		Input:      []string{"text", "image"},
		PriceInput: 8, PriceOutput: 40, PriceCacheRead: 0.2, PriceCacheWrite: 10,
	},

	// ---- Speculative: OpenAI ----
	// Public OpenAI API route. The ChatGPT/Codex subscription route is
	// represented separately below as provider "openai-codex".
	{
		Provider: "openai", ID: "gpt-5.1", DisplayName: "GPT-5.1",
		ContextWindow: 400000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 1.25, PriceOutput: 10, PriceCacheRead: 0.13,
		Speculative: true,
	},
	{
		Provider: "openai", ID: "gpt-5.2", DisplayName: "GPT-5.2",
		ContextWindow: 400000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 1.75, PriceOutput: 14, PriceCacheRead: 0.175,
		Speculative: true,
	},
	{
		Provider: "openai", ID: "gpt-5.4", DisplayName: "GPT-5.4",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 2.5, PriceOutput: 15, PriceCacheRead: 0.25,
		Speculative: true,
	},
	{
		Provider: "openai", ID: "gpt-5.4-mini", DisplayName: "GPT-5.4 mini",
		ContextWindow: 400000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.75, PriceOutput: 4.5, PriceCacheRead: 0.075,
		Speculative: true,
	},
	{
		Provider: "openai", ID: "gpt-5.5", DisplayName: "GPT-5.5",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 5, PriceOutput: 30, PriceCacheRead: 0.5,
		Speculative: true,
	},
	{
		Provider: "openai", ID: "gpt-5.6-luna", DisplayName: "GPT-5.6 Luna", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.2, PriceOutput: 1.2, PriceCacheRead: 0.02, PriceCacheWrite: 0.25,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      0.4, PriceOutputAbove: 1.8, PriceCacheReadAbove: 0.04, PriceCacheWriteAbove: 0.5,
		Speculative: true,
	},
	{
		Provider: "openai", ID: "gpt-5.6-sol", DisplayName: "GPT-5.6 Sol", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 4, PriceOutput: 20, PriceCacheRead: 0.4, PriceCacheWrite: 5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      8, PriceOutputAbove: 30, PriceCacheReadAbove: 0.8, PriceCacheWriteAbove: 10,
		Speculative: true,
	},
	{
		Provider: "openai", ID: "gpt-5.6-terra", DisplayName: "GPT-5.6 Terra", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 2, PriceOutput: 12, PriceCacheRead: 0.2, PriceCacheWrite: 2.5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      4, PriceOutputAbove: 18, PriceCacheReadAbove: 0.4, PriceCacheWriteAbove: 5,
		Speculative: true,
	},

	// ---- OpenAI / GPT-6 ----
	{
		Provider: "openai", ID: "gpt-6.1-terra", DisplayName: "GPT-6.1 Terra", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 1, PriceOutput: 5, PriceCacheRead: 0.05, PriceCacheWrite: 1.25,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      2, PriceOutputAbove: 7.5, PriceCacheReadAbove: 0.1, PriceCacheWriteAbove: 2.5,
	},
	{
		Provider: "openai", ID: "gpt-6.1-sol", DisplayName: "GPT-6.1 Sol", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 2, PriceOutput: 10, PriceCacheRead: 0.1, PriceCacheWrite: 2.5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      4, PriceOutputAbove: 15, PriceCacheReadAbove: 0.2, PriceCacheWriteAbove: 5,
	},
	{
		Provider: "openai", ID: "gpt-6-astra", DisplayName: "GPT-6 Astra", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 10, PriceOutput: 50, PriceCacheRead: 1, PriceCacheWrite: 12.5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      20, PriceOutputAbove: 75, PriceCacheReadAbove: 2, PriceCacheWriteAbove: 25,
	},
	{
		Provider: "openai", ID: "gpt-6-sol", DisplayName: "GPT-6 Sol", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 2, PriceOutput: 10, PriceCacheRead: 0.2, PriceCacheWrite: 2.5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      4, PriceOutputAbove: 15, PriceCacheReadAbove: 0.4, PriceCacheWriteAbove: 5,
	},
	{
		Provider: "openai", ID: "gpt-6-luna", DisplayName: "GPT-6 Luna", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.1, PriceOutput: 0.5, PriceCacheRead: 0.01, PriceCacheWrite: 0.125,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      0.2, PriceOutputAbove: 0.75, PriceCacheReadAbove: 0.02, PriceCacheWriteAbove: 0.25,
	},

	// ---- OpenAI Codex / ChatGPT subscription backend ----
	// Same model ids as the OpenAI family, but routed through the
	// ChatGPT Codex OAuth backend rather than api.openai.com.
	{
		Provider: "openai-codex", ID: "gpt-5.3-codex-spark", DisplayName: "GPT-5.3 Codex Spark",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 1.75, PriceOutput: 14, PriceCacheRead: 0.175,
		Speculative: true,
	},
	{
		Provider: "openai-codex", ID: "gpt-5.4", DisplayName: "GPT-5.4",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 2.5, PriceOutput: 15, PriceCacheRead: 0.25,
		Speculative: true,
	},
	{
		Provider: "openai-codex", ID: "gpt-5.4-mini", DisplayName: "GPT-5.4 mini",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.75, PriceOutput: 4.5, PriceCacheRead: 0.075,
		Speculative: true,
	},
	{
		Provider: "openai-codex", ID: "gpt-5.5", DisplayName: "GPT-5.5",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 5, PriceOutput: 30, PriceCacheRead: 0.5,
		Speculative: true,
	},
	{
		Provider: "openai-codex", ID: "gpt-5.6-luna", DisplayName: "GPT-5.6 Luna",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.2, PriceOutput: 1.2, PriceCacheRead: 0.02, PriceCacheWrite: 0.25,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      0.4, PriceOutputAbove: 1.8, PriceCacheReadAbove: 0.04, PriceCacheWriteAbove: 0.5,
		Speculative: true,
	},
	{
		Provider: "openai-codex", ID: "gpt-5.6-sol", DisplayName: "GPT-5.6 Sol",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 4, PriceOutput: 20, PriceCacheRead: 0.4, PriceCacheWrite: 5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      8, PriceOutputAbove: 30, PriceCacheReadAbove: 0.8, PriceCacheWriteAbove: 10,
		Speculative: true,
	},
	{
		Provider: "openai-codex", ID: "gpt-5.6-terra", DisplayName: "GPT-5.6 Terra",
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 2, PriceOutput: 12, PriceCacheRead: 0.2, PriceCacheWrite: 2.5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      4, PriceOutputAbove: 18, PriceCacheReadAbove: 0.4, PriceCacheWriteAbove: 5,
		Speculative: true,
	},
	{
		Provider: "openai-codex", ID: "gpt-6.1-terra", DisplayName: "GPT-6.1 Terra", API: APIResponses,
		ContextWindow: 500000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 1, PriceOutput: 5, PriceCacheRead: 0.05, PriceCacheWrite: 1.25,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      2, PriceOutputAbove: 7.5, PriceCacheReadAbove: 0.1, PriceCacheWriteAbove: 2.5,
	},
	{
		Provider: "openai-codex", ID: "gpt-6.1-sol", DisplayName: "GPT-6.1 Sol", API: APIResponses,
		ContextWindow: 500000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 2, PriceOutput: 10, PriceCacheRead: 0.1, PriceCacheWrite: 2.5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      4, PriceOutputAbove: 15, PriceCacheReadAbove: 0.2, PriceCacheWriteAbove: 5,
	},
	{
		Provider: "openai-codex", ID: "gpt-6-astra", DisplayName: "GPT-6 Astra", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 10, PriceOutput: 50, PriceCacheRead: 1, PriceCacheWrite: 12.5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      20, PriceOutputAbove: 75, PriceCacheReadAbove: 2, PriceCacheWriteAbove: 25,
	},
	{
		Provider: "openai-codex", ID: "gpt-6-sol", DisplayName: "GPT-6 Sol", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 2, PriceOutput: 10, PriceCacheRead: 0.2, PriceCacheWrite: 2.5,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      4, PriceOutputAbove: 15, PriceCacheReadAbove: 0.4, PriceCacheWriteAbove: 5,
	},
	{
		Provider: "openai-codex", ID: "gpt-6-luna", DisplayName: "GPT-6 Luna", API: APIResponses,
		ContextWindow: 272000, MaxOutput: 128000, Reasoning: true,
		PriceInput: 0.1, PriceOutput: 0.5, PriceCacheRead: 0.01, PriceCacheWrite: 0.125,
		PriceTierInputTokens: 272000,
		PriceInputAbove:      0.2, PriceOutputAbove: 0.75, PriceCacheReadAbove: 0.02, PriceCacheWriteAbove: 0.25,
	},
}

// ----- active (merged) catalog -----
//
// Callers should use Active() / FindModel / ModelsForProvider for
// lookups. They return the baked-in Catalog merged with any live
// models loaded via SetLiveModels.

var (
	activeMu              sync.RWMutex
	active                []Model // live overlay merged in via SetLiveModels; nil = none yet
	activeSet             bool    // true once SetLiveModels has run (even with empty live)
	atlaraModelGeneration uint64
	hopscotchGeneration   uint64
	managedModels         []Model                        // ephemeral models exposed by local model managers
	modelAvailability     = map[string]map[string]bool{} // account-specific, memory only
)

// SetLiveModels replaces the "live" overlay used by the active catalog.
// Typically called after a successful /v1/models discovery or on load
// from the on-disk cache.
func SetLiveModels(live []Model) {
	activeMu.Lock()
	defer activeMu.Unlock()
	activeSet = true
	if len(live) == 0 {
		active = nil
		return
	}
	active = MergeCatalog(live)
}

// Active returns the current merged catalog.
//
// When no live overlay has been set it returns the fully-assembled
// static Catalog. Reading Catalog here (rather than capturing it into
// a package-level var initializer) is load-bearing: the extended
// catalog in catalog_builtin.go / extra_models.go is appended from
// init() functions, which run AFTER package-level var initializers.
// Snapshotting Catalog at var-init time would freeze the picker to the
// curated seed list and drop every extra provider (openrouter, groq,
// xai, ...). Deferring the read to call time avoids that ordering trap.
func Active() []Model { return activeModels(true) }

// Known includes unavailable managed models for catalog discovery, not pickers.
func Known() []Model { return activeModels(false) }

func activeModels(availableOnly bool) []Model {
	activeMu.RLock()
	defer activeMu.RUnlock()
	src := active
	if !activeSet || src == nil {
		src = Catalog
	}
	out := make([]Model, len(src))
	copy(out, src)
	for i := range out {
		out[i].ReasoningLevelMap = maps.Clone(out[i].ReasoningLevelMap)
		out[i].Input = append([]string(nil), out[i].Input...)
	}
	if len(managedModels) == 0 {
		if availableOnly {
			return filterAvailableModels(out)
		}
		return out
	}
	index := make(map[string]int, len(out))
	for i, model := range out {
		index[model.Provider+"\x00"+model.ID] = i
	}
	for _, model := range managedModels {
		model.ReasoningLevelMap = maps.Clone(model.ReasoningLevelMap)
		model.Input = append([]string(nil), model.Input...)
		key := model.Provider + "\x00" + model.ID
		if i, ok := index[key]; ok {
			if out[i].Source == "user" {
				continue
			}
			out[i] = model
			continue
		}
		index[key] = len(out)
		out = append(out, model)
	}
	if availableOnly {
		return filterAvailableModels(out)
	}
	return out
}

// SetModelAvailability restricts a provider's visible catalog to the supplied
// account model IDs. A nil slice clears the restriction; an empty non-nil slice
// hides all models. This snapshot is not persisted in the shared model cache.
func SetModelAvailability(provider string, ids []string) {
	activeMu.Lock()
	defer activeMu.Unlock()
	if ids == nil {
		delete(modelAvailability, provider)
		return
	}
	allowed := make(map[string]bool, len(ids))
	for _, id := range ids {
		allowed[id] = true
	}
	modelAvailability[provider] = allowed
}

// Caller holds activeMu. Models is already a private copy.
func filterAvailableModels(models []Model) []Model {
	out := models[:0]
	for _, m := range models {
		allowed, restricted := modelAvailability[m.Provider]
		if (restricted && !allowed[m.ID]) || !ordinaryMiniMaxChoice(m) {
			continue
		}
		// Prefer Flash within MiniMax choices without reordering unrelated models.
		insert := len(out)
		if miniMaxFlash(m) {
			for i, existing := range out {
				if existing.Provider == m.Provider && miniMaxTextID(existing) != "" {
					insert = i
					break
				}
			}
		}
		out = append(out, m)
		copy(out[insert+1:], out[insert:len(out)-1])
		out[insert] = m
	}
	return out
}

// SetManagedModels replaces the ephemeral catalog entries supplied by local
// model managers. Unlike SetLiveModels, this does not disturb provider model
// discovery or its on-disk cache.
func SetManagedModels(models []Model) {
	activeMu.Lock()
	defer activeMu.Unlock()
	managedModels = append([]Model(nil), models...)
}

// SetManagedModelsForProvider replaces only one local server's entries.
func SetManagedModelsForProvider(providerID string, models []Model) {
	activeMu.Lock()
	defer activeMu.Unlock()
	setManagedModelsForProviderLocked(providerID, models)
}

// AtlaraModelGeneration returns the generation to capture before resolving
// the credential for account model discovery.
func AtlaraModelGeneration() uint64 {
	activeMu.RLock()
	defer activeMu.RUnlock()
	return atlaraModelGeneration
}

// PublishAtlaraModels ignores results from before a credential change.
func PublishAtlaraModels(generation uint64, models []Model) {
	activeMu.Lock()
	defer activeMu.Unlock()
	if generation == atlaraModelGeneration {
		setManagedModelsForProviderLocked("atlara", models)
	}
}

// ClearAtlaraModels drops account models and invalidates in-flight discovery.
func ClearAtlaraModels() {
	activeMu.Lock()
	defer activeMu.Unlock()
	atlaraModelGeneration++
	setManagedModelsForProviderLocked("atlara", nil)
}

// HopscotchModelGeneration returns the generation to capture before
// resolving the credential for account model discovery.
func HopscotchModelGeneration() uint64 {
	activeMu.RLock()
	defer activeMu.RUnlock()
	return hopscotchGeneration
}

// PublishHopscotchModels ignores results from before a credential change.
func PublishHopscotchModels(generation uint64, models []Model) {
	activeMu.Lock()
	defer activeMu.Unlock()
	if generation == hopscotchGeneration {
		setManagedModelsForProviderLocked("hopscotch", models)
	}
}

// ClearHopscotchModels drops account models and invalidates in-flight
// discovery.
func ClearHopscotchModels() {
	activeMu.Lock()
	defer activeMu.Unlock()
	hopscotchGeneration++
	setManagedModelsForProviderLocked("hopscotch", nil)
}

func setManagedModelsForProviderLocked(providerID string, models []Model) {
	kept := managedModels[:0]
	for _, m := range managedModels {
		if m.Provider != providerID {
			kept = append(kept, m)
		}
	}
	managedModels = kept
	for _, m := range models {
		if m.Provider == providerID {
			managedModels = append(managedModels, m)
		}
	}
}

// FindModel returns a Model by id, optionally constrained by provider.
// If provider is empty, the first matching id is returned. Looks up
// against the merged catalog, including models hidden by account availability.
// Existing sessions still need stable wire and pricing metadata after a refresh.
func FindModel(provider, id string) (Model, error) {
	lookupID := id
	if provider == "amazon-bedrock" && id == "amazon.ergo-1.0" {
		lookupID = resolveBedrockInferenceProfileID(id, "")
	}
	for _, m := range activeModels(false) {
		if m.ID == lookupID && (provider == "" || m.Provider == provider) {
			return m, nil
		}
	}
	return Model{}, fmt.Errorf("unknown model %q (provider=%q)", id, provider)
}

// ModelsForProvider returns all models for the given provider, from the
// merged active catalog.
func ModelsForProvider(provider string) []Model {
	var out []Model
	for _, m := range Active() {
		if m.Provider == provider {
			out = append(out, m)
		}
	}
	return out
}

// ComputeCost returns the USD cost for the given usage on model m.
func ComputeCost(m Model, u Usage) float64 {
	inputPrice := m.PriceInput
	outputPrice := m.PriceOutput
	cacheReadPrice := m.PriceCacheRead
	cacheWritePrice := m.PriceCacheWrite
	promptTokens := u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
	if m.PriceTierInputTokens > 0 && promptTokens > m.PriceTierInputTokens {
		inputPrice = m.PriceInputAbove
		outputPrice = m.PriceOutputAbove
		cacheReadPrice = m.PriceCacheReadAbove
		cacheWritePrice = m.PriceCacheWriteAbove
	}

	const per = 1_000_000.0
	return float64(u.InputTokens)*inputPrice/per +
		float64(u.OutputTokens)*outputPrice/per +
		float64(u.CacheReadTokens)*cacheReadPrice/per +
		float64(u.CacheWriteTokens)*cacheWritePrice/per
}
