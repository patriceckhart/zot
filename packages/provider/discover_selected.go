package provider

import (
	"context"
	"strings"
)

// DiscoverSelectedModels lists models for one canonical provider ID using only
// the supplied credential and loaded custom-provider configuration. It neither
// resolves credentials nor persists or installs the returned catalog. supported
// is false when no safe discovery adapter exists for the provider/auth method;
// a supported adapter returns true even when its request fails or lists no models.
// Copilot uses its token-owned endpoint and ignores baseURL. Public catalogs
// ignore credential. Anthropic, OpenAI, Google and Kimi accept only "apikey" or
// an empty authMethod (an already supplied API key), never OAuth credentials.
func DiscoverSelectedModels(ctx context.Context, providerID, credential, authMethod, baseURL string) ([]Model, bool, error) {
	switch providerID {
	case "anthropic", "openai", "google", "kimi":
		if authMethod != "" && authMethod != "apikey" {
			return nil, false, nil
		}
	}

	var models []Model
	var err error
	switch providerID {
	case "github-copilot":
		models, err = DiscoverCopilotModels(ctx, credential)
	case "anthropic":
		models, err = DiscoverAnthropic(ctx, credential, strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1"))
	case "openai":
		models, err = DiscoverOpenAI(ctx, credential, strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1"))
	case "google":
		models, err = DiscoverGoogle(ctx, credential, baseURL)
	case "kimi":
		if baseURL == "" {
			baseURL = "https://api.kimi.com/coding/v1"
		}
		// DiscoverOpenAI appends /v1/models, unlike the compatible adapters
		// that take a versioned base. Accept Kimi's coding and coding/v1 bases.
		baseURL = strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/v1")
		models, err = discoverOpenAIModels(ctx, providerID, credential, baseURL)
	case "xai":
		models, err = DiscoverXAI(ctx, credential, baseURL)
	case "yolo-auto":
		models, err = DiscoverYoloAuto(ctx, credential, baseURL)
	case "cheaperinference":
		models, err = DiscoverCheaperInference(ctx, credential, baseURL)
	case "opper":
		models, err = DiscoverOpper(ctx, credential, baseURL)
	case "openrouter":
		models, err = DiscoverOpenRouter(ctx, baseURL)
	case "gondola":
		models, err = DiscoverGondola(ctx, baseURL)
	case "runcrate":
		models, err = DiscoverRuncrate(ctx, baseURL)
	case "cloudgpu":
		models, err = DiscoverCloudGPU(ctx, baseURL)
	case "martllm", "uberllm":
		models, err = DiscoverMartLLM(ctx, baseURL)
	case "impact-relay":
		models, err = DiscoverImpactRelay(ctx, baseURL)
	case "atlascloud":
		models, err = DiscoverAtlasCloud(ctx, credential, baseURL)
	case "atlara":
		models, err = DiscoverAtlara(ctx, credential, baseURL)
	case "quicksilverpro":
		models, err = DiscoverQuickSilverPro(ctx, credential, baseURL)
	case "amazon-bedrock", "bedrock", "ollama", "local", LlamaCPPProviderID, LMStudioProviderID:
		return nil, false, nil
	default:
		// A built-in provider with custom endpoint overrides must not acquire
		// a guessed model-list contract just because it appears in models.json.
		for _, model := range Catalog {
			if model.Provider == providerID {
				return nil, false, nil
			}
		}
		cfg, ok := CustomProviders()[providerID]
		if !ok || !cfg.Discover || strings.TrimSpace(cfg.BaseURL) == "" {
			return nil, false, nil
		}
		if baseURL == "" {
			baseURL = cfg.BaseURL
		}
		if cfg.NoAuth {
			credential = ""
		}
		if cfg.API == "google" {
			models, err = DiscoverGoogleNamed(ctx, providerID, credential, baseURL)
		} else {
			models, err = DiscoverCustomProvider(ctx, providerID, baseURL, credential)
		}
	}
	return models, true, err
}
