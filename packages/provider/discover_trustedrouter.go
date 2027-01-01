package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// DiscoverTrustedRouter lists tool-capable chat models from TrustedRouter's
// public catalog. Image, video, audio, embedding and other non-chat models are
// excluded. TrustedRouter reports prices as decimal strings in USD per token.
func DiscoverTrustedRouter(ctx context.Context, baseURL string) ([]Model, error) {
	if baseURL == "" {
		baseURL = trustedrouterDefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	setTrustedRouterAttribution(req)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("trustedrouter discover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("trustedrouter discover http %d", resp.StatusCode)
	}
	var page struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			ContextLength int    `json:"context_length"`
			Architecture  struct {
				InputModalities  []string `json:"input_modalities"`
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
			TopProvider struct {
				MaxCompletionTokens int `json:"max_completion_tokens"`
			} `json:"top_provider"`
			SupportedParameters []string `json:"supported_parameters"`
			Pricing             struct {
				Prompt         string `json:"prompt"`
				Completion     string `json:"completion"`
				InputCacheRead string `json:"input_cache_read"`
			} `json:"pricing"`
			TrustedRouter struct {
				SupportsChat bool `json:"supports_chat"`
			} `json:"trustedrouter"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("trustedrouter discover parse: %w", err)
	}
	if page.Data == nil {
		return nil, fmt.Errorf("trustedrouter discover response is missing data")
	}
	out := make([]Model, 0, len(page.Data))
	seen := make(map[string]bool)
	for _, d := range page.Data {
		id := strings.TrimSpace(d.ID)
		chat := d.TrustedRouter.SupportsChat && slices.Equal(d.Architecture.OutputModalities, []string{"text"}) && slices.Contains(d.Architecture.InputModalities, "text")
		if id == "" || seen[id] || !chat || !slices.Contains(d.SupportedParameters, "tools") {
			continue
		}
		seen[id] = true
		display := d.Name
		if display == "" {
			display = id
		}
		window, output := d.ContextLength, d.TopProvider.MaxCompletionTokens
		if window <= 0 {
			window = customDiscoveryContextWindow
		}
		if output <= 0 || output > window {
			output = min(customDiscoveryMaxOutput, window)
		}
		input := []string{"text"}
		if slices.Contains(d.Architecture.InputModalities, "image") {
			input = append(input, "image")
		}
		out = append(out, Model{
			Provider:         "trustedrouter",
			ID:               id,
			DisplayName:      display,
			Input:            input,
			ContextWindow:    window,
			MaxOutput:        output,
			Reasoning:        openrouterSupportsReasoning(d.SupportedParameters),
			AdaptiveThinking: usesAdaptiveThinking(Model{ID: id}),
			PriceInput:       max(perMillionTokens(d.Pricing.Prompt), 0),
			PriceOutput:      max(perMillionTokens(d.Pricing.Completion), 0),
			PriceCacheRead:   max(perMillionTokens(d.Pricing.InputCacheRead), 0),
			BaseURL:          baseURL,
			Source:           "live",
		})
	}
	return out, nil
}
