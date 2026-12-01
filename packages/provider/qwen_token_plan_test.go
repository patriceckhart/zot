package provider

import (
	"testing"
)

func TestQwenTokenPlanCatalogAndEndpoint(t *testing.T) {
	for _, tc := range []struct {
		id, host string
		models   int
	}{
		{QwenTokenPlanID, "token-plan.maas.qwencloudapi.com", 20},
		{QwenTokenPlanCNID, "token-plan.maas.qianwenaiapi.com", 20},
		{QwenTokenPlanIndividualID, "token-plan.maas.qwencloudapi.com", 13},
		{QwenTokenPlanIndividualCNID, "token-plan.maas.qianwenaiapi.com", 13},
	} {
		t.Run(tc.id, func(t *testing.T) {
			client := NewQwenTokenPlan(tc.id, "synthetic", "").(*openaiClient)
			if client.baseURL != "https://"+tc.host+"/compatible-mode/v1" {
				t.Fatalf("unexpected endpoint %s", client.baseURL)
			}
			if got := len(ModelsForProvider(tc.id)); got != tc.models {
				t.Fatalf("catalog has %d models, want %d", got, tc.models)
			}
			m, err := FindModel(tc.id, QwenTokenPlanDefaultModel)
			if err != nil || m.Provider != tc.id || m.ContextWindow != 1000000 {
				t.Fatalf("unexpected default model: %+v, %v", m, err)
			}
		})
	}
}
