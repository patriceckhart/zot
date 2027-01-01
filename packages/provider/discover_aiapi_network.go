package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

type aiapiNetworkPrices struct {
	Input       float64 `json:"input_per_1m"`
	CachedInput float64 `json:"cached_input_per_1m"`
	CacheWrite  float64 `json:"cache_write_per_1m"`
	Output      float64 `json:"output_per_1m"`
}

// DiscoverAIAPINetwork lists AI API's text models with tool support. The list
// requires an API key and reports prices in USD per 1M tokens.
func DiscoverAIAPINetwork(ctx context.Context, apiKey, baseURL string) ([]Model, error) {
	if baseURL == "" {
		baseURL = aiapiNetworkDefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("aiapi-network discover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("aiapi-network discover HTTP %d", resp.StatusCode)
	}
	var page struct {
		Data []struct {
			ID              string             `json:"id"`
			Name            string             `json:"name"`
			Type            string             `json:"type"`
			ContextLength   int                `json:"context_length"`
			MaxOutputTokens int                `json:"max_output_tokens"`
			Features        []string           `json:"features"`
			Price           aiapiNetworkPrices `json:"price_usd"`
			LongPrompt      []struct {
				AboveTokens int                `json:"above_tokens"`
				Price       aiapiNetworkPrices `json:"price_usd"`
			} `json:"long_prompt_prices"`
		} `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 8<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("aiapi-network discover returned invalid model data")
	}
	if page.Data == nil {
		return nil, fmt.Errorf("aiapi-network discover response is missing data")
	}
	models := make([]Model, 0, len(page.Data))
	for _, d := range page.Data {
		id := strings.TrimSpace(d.ID)
		if id == "" || d.Type != "text" || !slices.Contains(d.Features, "tools") {
			continue
		}
		window := d.ContextLength
		if window <= 0 {
			window = customDiscoveryContextWindow
		}
		output := d.MaxOutputTokens
		if output <= 0 || output > window {
			output = min(customDiscoveryMaxOutput, window)
		}
		input := []string{"text"}
		if slices.Contains(d.Features, "vision") {
			input = append(input, "image")
		}
		m := Model{
			Provider:         "aiapi-network",
			ID:               id,
			DisplayName:      firstNonEmptyString(strings.TrimSpace(d.Name), id),
			Input:            input,
			ContextWindow:    window,
			MaxOutput:        output,
			Reasoning:        slices.Contains(d.Features, "reasoning"),
			AdaptiveThinking: usesAdaptiveThinking(Model{ID: id}),
			PriceInput:       d.Price.Input,
			PriceOutput:      d.Price.Output,
			PriceCacheRead:   d.Price.CachedInput,
			PriceCacheWrite:  d.Price.CacheWrite,
			BaseURL:          baseURL,
			Source:           "live",
		}
		if len(d.LongPrompt) > 0 {
			long := d.LongPrompt[0]
			m.PriceTierInputTokens = long.AboveTokens
			m.PriceInputAbove = long.Price.Input
			m.PriceOutputAbove = long.Price.Output
			m.PriceCacheReadAbove = long.Price.CachedInput
			m.PriceCacheWriteAbove = long.Price.CacheWrite
		}
		models = append(models, m)
	}
	return models, nil
}
