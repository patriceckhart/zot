package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

type atlascloudPrice struct {
	Type string `json:"type"`
	Cost string `json:"cost_usd"`
}

// DiscoverAtlasCloud lists text-output chat models from Atlas Cloud's model
// catalog, which requires an API key. Image-generation entries are excluded.
// Atlas Cloud reports prices in USD per token, converted here to USD per 1M.
func DiscoverAtlasCloud(ctx context.Context, apiKey, baseURL string) ([]Model, error) {
	if baseURL == "" {
		baseURL = atlascloudDefaultBaseURL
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
		return nil, fmt.Errorf("atlascloud discover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("atlascloud discover HTTP %d", resp.StatusCode)
	}
	type value struct {
		Value int `json:"value"`
	}
	var page struct {
		Data []struct {
			ID              string `json:"id"`
			Name            string `json:"name"`
			InputModalities []struct {
				Type            string `json:"type"`
				SupportedInputs struct {
					MaxContext value `json:"max_context_length"`
				} `json:"supported_inputs"`
				Pricing []atlascloudPrice `json:"pricing"`
			} `json:"input_modalities"`
			OutputModalities []struct {
				Type                string                     `json:"type"`
				SupportedParameters map[string]json.RawMessage `json:"supported_parameters"`
				MaxLength           value                      `json:"max_length"`
				Pricing             []atlascloudPrice          `json:"pricing"`
			} `json:"output_modalities"`
		} `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 8<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("atlascloud discover returned invalid model data")
	}
	if page.Data == nil {
		return nil, fmt.Errorf("atlascloud discover response is missing data")
	}
	models := make([]Model, 0, len(page.Data))
	seen := make(map[string]bool)
	for _, d := range page.Data {
		id := strings.TrimSpace(d.ID)
		// The catalog also lists image generators with a text output
		// modality, which Chat Completions cannot serve.
		if id == "" || seen[id] || strings.Contains(strings.ToLower(id), "image") ||
			len(d.OutputModalities) != 1 || d.OutputModalities[0].Type != "text" {
			continue
		}
		seen[id] = true
		out := d.OutputModalities[0]
		var input []string
		var window int
		var prices []atlascloudPrice
		for _, in := range d.InputModalities {
			input = append(input, in.Type)
			if in.Type == "text" {
				window = in.SupportedInputs.MaxContext.Value
				prices = in.Pricing
			}
		}
		if !slices.Contains(input, "text") {
			continue
		}
		prices = append(prices, out.Pricing...)
		if window <= 0 {
			window = customDiscoveryContextWindow
		}
		output := out.MaxLength.Value
		if output <= 0 || output > window {
			output = min(customDiscoveryMaxOutput, window)
		}
		modelInput := []string{"text"}
		if slices.Contains(input, "image") {
			modelInput = append(modelInput, "image")
		}
		models = append(models, Model{
			Provider:         "atlascloud",
			ID:               id,
			DisplayName:      firstNonEmptyString(strings.TrimSpace(d.Name), id),
			Input:            modelInput,
			ContextWindow:    window,
			MaxOutput:        output,
			Reasoning:        out.SupportedParameters["reasoning"] != nil,
			AdaptiveThinking: usesAdaptiveThinking(Model{ID: id}),
			PriceInput:       atlascloudPerMillion(prices, "prompt"),
			PriceOutput:      atlascloudPerMillion(prices, "completion"),
			PriceCacheRead:   atlascloudPerMillion(prices, "cached_prompt"),
			PriceCacheWrite:  atlascloudPerMillion(prices, "cache_write"),
			BaseURL:          baseURL,
			Source:           "live",
		})
	}
	return models, nil
}

// atlascloudPerMillion returns the USD-per-1M-token price of the first entry
// of the given type, or 0 when it is absent or malformed.
func atlascloudPerMillion(prices []atlascloudPrice, kind string) float64 {
	for _, p := range prices {
		if p.Type != kind {
			continue
		}
		v, err := strconv.ParseFloat(p.Cost, 64)
		if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
			return 0
		}
		return math.Round(v*1e6*1e6) / 1e6
	}
	return 0
}
