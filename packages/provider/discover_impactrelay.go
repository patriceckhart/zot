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

// DiscoverImpactRelay lists tool-capable chat models from Impact Relay's
// public catalog. Models without text output are excluded. Impact Relay
// reports input, output, cache-read, and cache-write prices in USD per 1M
// tokens.
func DiscoverImpactRelay(ctx context.Context, baseURL string) ([]Model, error) {
	if baseURL == "" {
		baseURL = impactRelayDefaultBaseURL
	}
	baseURL = strings.TrimRight(baseURL, "/")
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("impact-relay discover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("impact-relay discover http %d", resp.StatusCode)
	}
	var page struct {
		Data []struct {
			ID               string   `json:"id"`
			DisplayName      string   `json:"display_name"`
			ContextLength    int      `json:"context_length"`
			MaxOutputTokens  int      `json:"max_output_tokens"`
			Capabilities     []string `json:"capabilities"`
			ReasoningEfforts []string `json:"reasoning_efforts"`
			Architecture     struct {
				InputModalities  []string `json:"input_modalities"`
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
			Pricing struct {
				Input       float64 `json:"input"`
				Output      float64 `json:"output"`
				CachedInput float64 `json:"cached_input"`
				CacheWrite  float64 `json:"cache_write"`
			} `json:"pricing"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("impact-relay discover parse: %w", err)
	}
	if page.Data == nil {
		return nil, fmt.Errorf("impact-relay discover response is missing data")
	}
	out := make([]Model, 0, len(page.Data))
	seen := make(map[string]bool)
	for _, d := range page.Data {
		id := strings.TrimSpace(d.ID)
		chat := slices.Equal(d.Architecture.OutputModalities, []string{"text"}) && slices.Contains(d.Architecture.InputModalities, "text")
		if id == "" || seen[id] || !chat || !slices.Contains(d.Capabilities, "tools") {
			continue
		}
		seen[id] = true
		display := strings.TrimSpace(d.DisplayName)
		if display == "" {
			display = id
		}
		window, output := d.ContextLength, d.MaxOutputTokens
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
			Provider:          "impact-relay",
			ID:                id,
			DisplayName:       display,
			Input:             input,
			ContextWindow:     window,
			MaxOutput:         output,
			Reasoning:         slices.Contains(d.Capabilities, "reasoning"),
			ReasoningLevelMap: impactRelayReasoningLevels(d.ReasoningEfforts),
			AdaptiveThinking:  usesAdaptiveThinking(Model{ID: id}),
			PriceInput:        max(d.Pricing.Input, 0),
			PriceOutput:       max(d.Pricing.Output, 0),
			PriceCacheRead:    max(d.Pricing.CachedInput, 0),
			PriceCacheWrite:   max(d.Pricing.CacheWrite, 0),
			BaseURL:           baseURL,
			Source:            "live",
		})
	}
	return out, nil
}

// A supplied list limits the selectable levels. Preserve the advertised wire
// spelling because zot's canonical level can differ from it (e.g. "minimal").
func impactRelayReasoningLevels(efforts []string) map[string]string {
	if efforts == nil {
		return nil
	}
	levels := make(map[string]string, len(reasoningLevelOrder)-1)
	for _, level := range reasoningLevelOrder[1:] {
		levels[level] = ""
	}
	for _, effort := range efforts {
		level := NormalizeReasoning(effort)
		if _, known := levels[level]; known {
			levels[level] = strings.TrimSpace(effort)
		}
	}
	return levels
}
