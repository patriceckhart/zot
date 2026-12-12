package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"
)

// atlaraNonChatModelID matches the embedding, image-generation, transcription
// and speech models Atlara's /models also lists, which Chat Completions cannot
// serve. The list itself has no kind field.
var atlaraNonChatModelID = regexp.MustCompile(`(?i)embed|image|flux|whisper|transcri|tts|speech|rerank`)

// atlaraDiscoveryMaxOutput is the output limit used when Atlara's catalogue
// gives a context window: the catalogue lists no output limit.
const atlaraDiscoveryMaxOutput = 8192

type atlaraCatalogueEntry struct {
	ModelID       string   `json:"model_id"`
	Capabilities  []string `json:"capabilities"`
	ContextWindow int      `json:"context_window"`
	PriceIn       float64  `json:"price_in"`
	PriceOut      float64  `json:"price_out"`
	Deprecated    bool     `json:"deprecated"`
}

// DiscoverAtlara lists chat models from Atlara's model list, which requires an
// API key. Context windows, vision, reasoning and prices (USD per 1M tokens)
// come from Atlara's public /model-catalogue when it answers; without it the
// models keep conservative defaults.
func DiscoverAtlara(ctx context.Context, apiKey, baseURL string) ([]Model, error) {
	if baseURL == "" {
		baseURL = atlaraDefaultBaseURL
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
		return nil, fmt.Errorf("atlara discover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("atlara discover HTTP %d", resp.StatusCode)
	}
	var page struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 8<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("atlara discover returned invalid model data")
	}
	if page.Data == nil {
		return nil, fmt.Errorf("atlara discover response is missing data")
	}
	catalogue := atlaraCatalogue(ctx, client, baseURL)
	models := make([]Model, 0, len(page.Data))
	seen := make(map[string]bool)
	for _, d := range page.Data {
		id := strings.TrimSpace(d.ID)
		if id == "" || seen[id] || atlaraNonChatModelID.MatchString(id) {
			continue
		}
		entry, known := catalogue[id]
		if known && (entry.Deprecated || !slices.Contains(entry.Capabilities, "chat")) {
			continue
		}
		seen[id] = true
		window, output := customDiscoveryContextWindow, customDiscoveryMaxOutput
		if entry.ContextWindow > 0 {
			window = entry.ContextWindow
			output = min(atlaraDiscoveryMaxOutput, window)
		}
		input := []string{"text"}
		if slices.Contains(entry.Capabilities, "vision") {
			input = append(input, "image")
		}
		models = append(models, Model{
			Provider:         "atlara",
			ID:               id,
			DisplayName:      firstNonEmptyString(strings.TrimSpace(d.DisplayName), id),
			Input:            input,
			ContextWindow:    window,
			MaxOutput:        output,
			Reasoning:        slices.Contains(entry.Capabilities, "reasoning"),
			AdaptiveThinking: usesAdaptiveThinking(Model{ID: id}),
			PriceInput:       atlaraPrice(entry.PriceIn),
			PriceOutput:      atlaraPrice(entry.PriceOut),
			BaseURL:          baseURL,
			Source:           "live",
		})
	}
	return models, nil
}

// atlaraCatalogue fetches Atlara's public model catalogue, keyed by model id.
// It is metadata only: any failure returns an empty map.
func atlaraCatalogue(ctx context.Context, client *http.Client, baseURL string) map[string]atlaraCatalogueEntry {
	out := make(map[string]atlaraCatalogueEntry)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/model-catalogue", nil)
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
		Data []atlaraCatalogueEntry `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 16<<20)).Decode(&page); err != nil {
		return out
	}
	for _, e := range page.Data {
		if id := strings.TrimSpace(e.ModelID); id != "" {
			out[id] = e
		}
	}
	return out
}

func atlaraPrice(v float64) float64 {
	if v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}
