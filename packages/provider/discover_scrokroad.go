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

// scrokroadDiscoveryMaxOutput caps the output limit sent with each request.
// Scrokroad holds a request's maximum cost (prompt plus output limit) while it
// runs, so sending a model's full published limit would tie up more balance
// than a coding turn needs.
const scrokroadDiscoveryMaxOutput = 32768

// DiscoverScrokroad lists tool-capable models from Scrokroad's model list,
// which requires an API key. Prices arrive in USD per token.
func DiscoverScrokroad(ctx context.Context, apiKey, baseURL string) ([]Model, error) {
	if baseURL == "" {
		baseURL = scrokroadDefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("scrokroad discover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("scrokroad discover http %d", resp.StatusCode)
	}
	var page struct {
		Data []struct {
			ID                  string   `json:"id"`
			DisplayName         string   `json:"display_name"`
			ContextLength       int      `json:"context_length"`
			SupportedParameters []string `json:"supported_parameters"`
			Architecture        struct {
				InputModalities []string `json:"input_modalities"`
			} `json:"architecture"`
			Pricing struct {
				Prompt         string `json:"prompt"`
				Completion     string `json:"completion"`
				InputCacheRead string `json:"input_cache_read"`
			} `json:"pricing"`
			Scrokroad struct {
				MaxOutputTokens int  `json:"max_output_tokens"`
				SupportsTools   bool `json:"supports_tools"`
			} `json:"scrokroad"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("scrokroad discover parse: %w", err)
	}
	if page.Data == nil {
		return nil, fmt.Errorf("scrokroad discover response is missing data")
	}
	out := make([]Model, 0, len(page.Data))
	seen := make(map[string]bool)
	for _, d := range page.Data {
		id := strings.TrimSpace(d.ID)
		if id == "" || seen[id] || !d.Scrokroad.SupportsTools {
			continue
		}
		seen[id] = true
		window, output := d.ContextLength, min(d.Scrokroad.MaxOutputTokens, scrokroadDiscoveryMaxOutput)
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
			Provider:       "scrokroad",
			ID:             id,
			DisplayName:    firstNonEmptyString(strings.TrimSpace(d.DisplayName), id),
			Input:          input,
			ContextWindow:  window,
			MaxOutput:      output,
			Reasoning:      slices.Contains(d.SupportedParameters, "reasoning_effort"),
			PriceInput:     max(perMillionTokens(d.Pricing.Prompt), 0),
			PriceOutput:    max(perMillionTokens(d.Pricing.Completion), 0),
			PriceCacheRead: max(perMillionTokens(d.Pricing.InputCacheRead), 0),
			BaseURL:        baseURL,
			Source:         "live",
		})
	}
	return out, nil
}
