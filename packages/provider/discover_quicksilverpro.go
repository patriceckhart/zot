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

// quicksilverproCatalogueURL is QuickSilver Pro's public model feed. Tests
// replace it with a local server.
var quicksilverproCatalogueURL = "https://quicksilverpro.io/pricing.json"

// quicksilverproDiscoveryMaxOutput is the output limit for models whose limit
// the feed leaves out.
const quicksilverproDiscoveryMaxOutput = 8192

type quicksilverproCatalogueEntry struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Capabilities []string `json:"capabilities"`
	MaxOutput    int      `json:"max_output_tokens"`
	PriceIn      float64  `json:"input_per_1m"`
	PriceOut     float64  `json:"output_per_1m"`
	PriceCached  float64  `json:"cached_input_per_1m"`
	PriceWrite   float64  `json:"cache_write_per_1m"`
}

// DiscoverQuickSilverPro lists chat models from QuickSilver Pro's model list,
// which requires an API key. Names, output limits, reasoning and prices (USD
// per 1M tokens) come from the public model feed when it answers; without it
// the models keep conservative defaults.
func DiscoverQuickSilverPro(ctx context.Context, apiKey, baseURL string) ([]Model, error) {
	if baseURL == "" {
		baseURL = quicksilverproDefaultBaseURL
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
		return nil, fmt.Errorf("quicksilverpro discover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("quicksilverpro discover HTTP %d", resp.StatusCode)
	}
	var page struct {
		Data []struct {
			ID            string   `json:"id"`
			ContextLength int      `json:"context_length"`
			SupportedAPIs []string `json:"supported_apis"`
			Architecture  struct {
				InputModalities  []string `json:"input_modalities"`
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
		} `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 8<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("quicksilverpro discover returned invalid model data")
	}
	if page.Data == nil {
		return nil, fmt.Errorf("quicksilverpro discover response is missing data")
	}
	catalogue := quicksilverproCatalogue(ctx, client)
	models := make([]Model, 0, len(page.Data))
	seen := make(map[string]bool)
	for _, d := range page.Data {
		id := strings.TrimSpace(d.ID)
		chat := slices.Contains(d.SupportedAPIs, "chat.completions") &&
			slices.Contains(d.Architecture.InputModalities, "text") &&
			slices.Equal(d.Architecture.OutputModalities, []string{"text"})
		if id == "" || seen[id] || !chat {
			continue
		}
		seen[id] = true
		entry := catalogue[id]
		window := d.ContextLength
		if window <= 0 {
			window = customDiscoveryContextWindow
		}
		output := entry.MaxOutput
		if output <= 0 || output > window {
			output = min(quicksilverproDiscoveryMaxOutput, window)
		}
		input := []string{"text"}
		if slices.Contains(d.Architecture.InputModalities, "image") {
			input = append(input, "image")
		}
		models = append(models, Model{
			Provider:         "quicksilverpro",
			ID:               id,
			DisplayName:      firstNonEmptyString(strings.TrimSpace(entry.Name), id),
			Input:            input,
			ContextWindow:    window,
			MaxOutput:        output,
			Reasoning:        slices.Contains(entry.Capabilities, "reasoning"),
			AdaptiveThinking: usesAdaptiveThinking(Model{ID: id}),
			PriceInput:       max(entry.PriceIn, 0),
			PriceOutput:      max(entry.PriceOut, 0),
			PriceCacheRead:   max(entry.PriceCached, 0),
			PriceCacheWrite:  max(entry.PriceWrite, 0),
			BaseURL:          baseURL,
			Source:           "live",
		})
	}
	return models, nil
}

// quicksilverproCatalogue fetches the public model feed, keyed by model id. It
// is metadata only and sent without the key: any failure returns an empty map.
func quicksilverproCatalogue(ctx context.Context, client *http.Client) map[string]quicksilverproCatalogueEntry {
	out := make(map[string]quicksilverproCatalogueEntry)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, quicksilverproCatalogueURL, nil)
	if err != nil {
		return out
	}
	resp, err := client.Do(req)
	if err != nil {
		return out
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return out
	}
	var page struct {
		Models []quicksilverproCatalogueEntry `json:"models"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 8<<20)).Decode(&page); err != nil {
		return out
	}
	for _, e := range page.Models {
		out[e.ID] = e
	}
	return out
}
