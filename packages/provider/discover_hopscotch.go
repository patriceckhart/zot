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

// DiscoverHopscotch lists chat models from Hopscotch's model list, which
// requires an API key. IDs are pinned provider/model; the list also carries
// embedding, image, audio and video models, which are dropped by their
// endpoint families, as are models past their deprecation time (Unix
// milliseconds). The list has no reasoning flag, so models are not marked
// as reasoning and requests send max_tokens without reasoning_effort.
func DiscoverHopscotch(ctx context.Context, apiKey, baseURL string) ([]Model, error) {
	if baseURL == "" {
		baseURL = hopscotchDefaultBaseURL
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
		return nil, fmt.Errorf("hopscotch discover: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("hopscotch discover HTTP %d", resp.StatusCode)
	}
	var page struct {
		Data []struct {
			ID   string `json:"id"`
			Meta struct {
				DisplayName      string   `json:"display_name"`
				ContextWindow    int      `json:"context_window_tokens"`
				MaxOutput        int      `json:"max_output_tokens"`
				EndpointFamilies []string `json:"endpoint_families"`
				ModalitiesIn     []string `json:"modalities_in"`
				DeprecatedAt     *int64   `json:"deprecated_at"`
				Capabilities     struct {
					Vision string `json:"vision"`
				} `json:"capabilities"`
			} `json:"uniblock"`
		} `json:"data"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 16<<20)).Decode(&page); err != nil {
		return nil, fmt.Errorf("hopscotch discover returned invalid model data")
	}
	if page.Data == nil {
		return nil, fmt.Errorf("hopscotch discover response is missing data")
	}
	models := make([]Model, 0, len(page.Data))
	seen := make(map[string]bool)
	now := time.Now().UnixMilli()
	for _, d := range page.Data {
		id := strings.TrimSpace(d.ID)
		meta := d.Meta
		if id == "" || seen[id] || !strings.Contains(id, "/") || (meta.DeprecatedAt != nil && *meta.DeprecatedAt <= now) ||
			!slices.Contains(meta.EndpointFamilies, "chat_completions") {
			continue
		}
		seen[id] = true
		window := meta.ContextWindow
		if window <= 0 {
			window = customDiscoveryContextWindow
		}
		output := meta.MaxOutput
		if output <= 0 || output > window {
			output = min(customDiscoveryMaxOutput, window)
		}
		input := []string{"text"}
		if meta.Capabilities.Vision == "yes" || slices.Contains(meta.ModalitiesIn, "image") {
			input = append(input, "image")
		}
		models = append(models, Model{
			Provider:      "hopscotch",
			ID:            id,
			DisplayName:   firstNonEmptyString(strings.TrimSpace(meta.DisplayName), id),
			Input:         input,
			ContextWindow: window,
			MaxOutput:     output,
			BaseURL:       baseURL,
			Source:        "live",
		})
	}
	return models, nil
}
