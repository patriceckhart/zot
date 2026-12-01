package provider

const (
	QwenTokenPlanID             = "qwen-token-plan"
	QwenTokenPlanCNID           = "qwen-token-plan-cn"
	QwenTokenPlanIndividualID   = "qwen-token-plan-individual"
	QwenTokenPlanIndividualCNID = "qwen-token-plan-individual-cn"
	QwenTokenPlanDefaultModel   = "qwen3.8-flash"
)

var qwenTokenPlans = map[string]struct {
	key, sharedKey    string
	china, individual bool
}{
	QwenTokenPlanID:             {"QWEN_TOKEN_PLAN_TEAM_API_KEY", "QWEN_TOKEN_PLAN_API_KEY", false, false},
	QwenTokenPlanCNID:           {"QWEN_TOKEN_PLAN_TEAM_CN_API_KEY", "QWEN_TOKEN_PLAN_CN_API_KEY", true, false},
	QwenTokenPlanIndividualID:   {"QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY", "QWEN_TOKEN_PLAN_API_KEY", false, true},
	QwenTokenPlanIndividualCNID: {"QWEN_TOKEN_PLAN_INDIVIDUAL_CN_API_KEY", "QWEN_TOKEN_PLAN_CN_API_KEY", true, true},
}

func QwenTokenPlanEnvKeys(id string) (primary, fallback string) {
	p := qwenTokenPlans[id]
	return p.key, p.sharedKey
}

func NewQwenTokenPlan(id, apiKey, baseURL string) Client {
	endpoint := "https://token-plan.maas.qwencloudapi.com/compatible-mode/v1"
	if qwenTokenPlans[id].china {
		endpoint = "https://token-plan.maas.qianwenaiapi.com/compatible-mode/v1"
	}
	return NewOpenAICompat(id, apiKey, baseURL, endpoint)
}

func qwenTokenPlanEfforts(id string) []string {
	switch id {
	case "qwen3.8-flash", "qwen3.8-max":
		return []string{"", "low", "medium", "xhigh"}
	case "qwen4-max":
		return []string{"", "low", "high", "xhigh"}
	case "deepseek-v4-pro", "glm-5", "glm-5.1", "glm-5.2":
		return []string{"", "high", "max"}
	case "deepseek-v4-flash-0731", "deepseek-v4-pro-0813", "deepseek-v4.1-flash", "deepseek-v4.1-flash-1017", "glm-5.3":
		return []string{"", "low", "high", "max"}
	}
	return nil
}

func init() {
	// Text model limits from models.dev's international and China catalogs.
	models := []struct {
		id, name        string
		context, output int
		individual      bool
	}{
		{"MiniMax-M2.5", "MiniMax M2.5", 196608, 32768, false},
		{"deepseek-v4-flash-0731", "DeepSeek V4 Flash 0731", 1000000, 384000, true},
		{"deepseek-v4-pro", "DeepSeek V4 Pro", 1000000, 384000, true},
		{"deepseek-v4-pro-0813", "DeepSeek V4 Pro 0813", 1000000, 384000, true},
		{"deepseek-v4.1-flash", "DeepSeek V4.1 Flash", 1000000, 384000, true},
		{"deepseek-v4.1-flash-1017", "DeepSeek V4.1 Flash 1017", 1000000, 384000, true},
		{"glm-5", "GLM-5", 202752, 16384, false},
		{"glm-5.1", "GLM-5.1", 202752, 128000, false},
		{"glm-5.2", "GLM-5.2", 1000000, 131072, true},
		{"glm-5.3", "GLM-5.3", 1000000, 131072, true},
		{"kimi-k2.5", "Kimi K2.5", 262144, 98304, false},
		{"kimi-k2.6", "Kimi K2.6", 262144, 262144, false},
		{"kimi-k2.7-code", "Kimi K2.7 Code", 262144, 16384, false},
		{"qwen3.6-flash", "Qwen3.6 Flash", 1000000, 65536, true},
		{"qwen3.6-plus", "Qwen3.6 Plus", 1000000, 65536, false},
		{"qwen3.7-max", "Qwen3.7 Max", 1000000, 131072, true},
		{"qwen3.7-plus", "Qwen3.7 Plus", 1000000, 65536, true},
		{QwenTokenPlanDefaultModel, "Qwen3.8 Flash", 1000000, 131072, true},
		{"qwen3.8-max", "Qwen3.8 Max", 1000000, 131072, true},
		{"qwen4-max", "Qwen4 Max", 1000000, 262144, true},
	}
	var catalog []Model
	for _, id := range []string{QwenTokenPlanID, QwenTokenPlanCNID, QwenTokenPlanIndividualID, QwenTokenPlanIndividualCNID} {
		for _, m := range models {
			if qwenTokenPlans[id].individual && !m.individual {
				continue
			}
			catalog = append(catalog, Model{Provider: id, ID: m.id, DisplayName: m.name,
				ContextWindow: m.context, MaxOutput: m.output, Reasoning: true})
		}
	}
	Catalog = appendCatalog(Catalog, catalog)
}
