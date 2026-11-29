package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
)

// DiscoverCopilotAvailableModels lists the account's selectable tool-capable
// models. It does not enable model policies or persist account-specific data.
func DiscoverCopilotAvailableModels(ctx context.Context, pat string) ([]string, error) {
	models, err := DiscoverCopilotModels(ctx, pat)
	if err != nil {
		return nil, err
	}
	return copilotModelIDs(models), nil
}

// DiscoverCopilotModels lists the account's selectable tool-capable models,
// retaining curated routing, limits, and pricing with live input capabilities.
// It does not enable model policies or persist account-specific data.
func DiscoverCopilotModels(ctx context.Context, pat string) ([]Model, error) {
	token, err := copilotCache.get(ctx, pat)
	if err != nil {
		return nil, err
	}
	baseURL := token.baseURL
	if baseURL == "" {
		baseURL = copilotDefaultBaseURL
	}
	client := &http.Client{Transport: &copilotRefreshTransport{inner: http.DefaultTransport, pat: pat}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-GitHub-Api-Version", "2026-06-01")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("copilot model discovery: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("copilot model discovery: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("copilot model discovery: %w", err)
	}
	// The fallback is deliberately restricted to the individual endpoint.
	individual := baseURL == copilotDefaultBaseURL
	return parseCopilotModels(body, individual)
}

func parseCopilotAvailableModels(body []byte, allowPolicyFallback bool) ([]string, error) {
	models, err := parseCopilotModels(body, allowPolicyFallback)
	if err != nil {
		return nil, err
	}
	return copilotModelIDs(models), nil
}

func copilotModelIDs(models []Model) []string {
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	return ids
}

func parseCopilotModels(body []byte, allowPolicyFallback bool) ([]Model, error) {
	var catalog struct {
		Data []struct {
			ID     string `json:"id"`
			Picker bool   `json:"model_picker_enabled"`
			Policy struct {
				State string `json:"state"`
			} `json:"policy"`
			Capabilities struct {
				Supports struct {
					ToolCalls *bool `json:"tool_calls"`
					Vision    *bool `json:"vision"`
				} `json:"supports"`
			} `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &catalog); err != nil || catalog.Data == nil {
		return nil, fmt.Errorf("copilot model discovery: invalid models response")
	}
	// Use the static catalog, not an earlier account-specific discovery snapshot.
	curated := make(map[string]Model)
	for _, m := range Catalog {
		if m.Provider == "github-copilot" {
			if _, exists := curated[m.ID]; !exists {
				curated[m.ID] = m
			}
		}
	}
	picker := make([]Model, 0)
	enabled := make([]Model, 0)
	seen := make(map[string]bool)
	for _, m := range catalog.Data {
		if m.ID == "" || seen[m.ID] || (m.Capabilities.Supports.ToolCalls != nil && !*m.Capabilities.Supports.ToolCalls) {
			continue
		}
		seen[m.ID] = true
		model, ok := curated[m.ID]
		if !ok {
			model = Model{Provider: "github-copilot", ID: m.ID, DisplayName: m.ID}
		}
		model.Source = "live"
		model.Speculative = false
		// Missing or null vision is unknown, not a negative capability claim.
		model.Input = nil
		if vision := m.Capabilities.Supports.Vision; vision != nil {
			model.Input = []string{"text"}
			if *vision {
				model.Input = append(model.Input, "image")
			}
		}
		if m.Picker && m.Policy.State != "disabled" {
			picker = append(picker, model)
		}
		if m.Policy.State == "enabled" {
			enabled = append(enabled, model)
		}
	}
	if len(picker) == 0 && allowPolicyFallback {
		return enabled, nil
	}
	return picker, nil
}
