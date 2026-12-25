package provider

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

const openaiDefaultBaseURL = "https://api.openai.com"

// versionSegmentSuffix matches a trailing API version segment such as
// "/v1" or Z.AI's "/v4".
var versionSegmentSuffix = regexp.MustCompile(`/v\d+$`)

// openCodeSessionHeader is the routing/caching header OpenCode Go requires.
// See https://opencode.ai/docs/go/#where-can-i-use-it
const openCodeSessionHeader = "x-opencode-session"

// setOpenCodeSessionHeader stamps the conversation id onto requests for
// providers that require it (currently opencode-go). Other providers ignore
// req.SessionID here, mirroring how buildRequest only forwards it to
// OpenRouter. Empty session ids send nothing.
func setOpenCodeSessionHeader(httpReq *http.Request, providerName, sessionID string) {
	if providerName != "opencode-go" || sessionID == "" {
		return
	}
	httpReq.Header.Set(openCodeSessionHeader, sessionID)
}

// setAttributionHeaders identifies zot to gateways that rank or classify
// calling apps. The full OpenRouter set is sent when either the provider name
// or the endpoint itself is OpenRouter; TrustedRouter gets the URL and title.
func (c *openaiClient) setAttributionHeaders(httpReq *http.Request) {
	if c.Name() == "trustedrouter" {
		setTrustedRouterAttribution(httpReq)
		return
	}
	if c.Name() != "openrouter" && !isOpenRouterURL(httpReq.URL) {
		return
	}
	setOpenRouterAttribution(httpReq)
}

// chatCompletionsURL builds the chat-completions endpoint for an
// OpenAI-compatible base URL. A base that already carries an API
// version segment gets "/chat/completions" appended directly; a bare
// host (e.g. api.openai.com) gets the conventional "/v1/chat/completions".
//
// Matching any "/vN" segment (not just "/v1") keeps Z.AI's coding-plan
// base, which ends in "/paas/v4", from getting a spurious "/v1" that
// yields ".../paas/v4/v1/chat/completions" and a 404.
func chatCompletionsURL(baseURL string) string {
	if versionSegmentSuffix.MatchString(baseURL) {
		return baseURL + "/chat/completions"
	}
	return baseURL + "/v1/chat/completions"
}

type openaiClient struct {
	apiKey              string
	baseURL             string
	chatCompletionsPath string
	name                string
	oauth               bool // when true, apiKey actually holds an OAuth access token
	headers             map[string]string
	http                *http.Client
}

// NewOpenAI creates an OpenAI client using an API key. baseURL may be empty.
func NewOpenAI(apiKey, baseURL string) Client {
	if baseURL == "" {
		baseURL = openaiDefaultBaseURL
	}
	return &openaiClient{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		name:    "openai",
		http:    &http.Client{Timeout: 0},
	}
}

// NewOpenAIOAuth creates an OpenAI client using a subscription OAuth access token.
// The token is sent as an HTTP Bearer credential on the standard chat/completions endpoint.
func NewOpenAIOAuth(accessToken, baseURL string) Client {
	if baseURL == "" {
		baseURL = openaiDefaultBaseURL
	}
	return &openaiClient{
		apiKey:  accessToken,
		baseURL: strings.TrimRight(baseURL, "/"),
		name:    "openai",
		oauth:   true,
		http:    &http.Client{Timeout: 0},
	}
}

// NewKimi creates a Kimi/Moonshot client. Kimi's chat API is OpenAI-compatible.
func NewKimi(apiKey, baseURL string) Client {
	return NewKimiWithHeaders(apiKey, baseURL, nil)
}

// NewDeepSeek creates a DeepSeek client. DeepSeek's chat API is
// OpenAI-compatible at https://api.deepseek.com/v1.
func NewDeepSeek(apiKey, baseURL string) Client {
	if baseURL == "" {
		baseURL = "https://api.deepseek.com/v1"
	}
	return &openaiClient{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		name:    "deepseek",
		http:    &http.Client{Timeout: 0},
	}
}

// NewKimiWithHeaders creates a Kimi/Moonshot client with extra headers.
// Subscription tokens from Kimi Code need the official CLI's X-Msh-* headers.
func NewKimiWithHeaders(apiKey, baseURL string, headers map[string]string) Client {
	if baseURL == "" {
		baseURL = "https://api.kimi.com/coding/v1"
	}
	return &openaiClient{
		apiKey:  apiKey,
		baseURL: strings.TrimRight(baseURL, "/"),
		name:    "kimi",
		headers: headers,
		http:    &http.Client{Timeout: 0},
	}
}

func (c *openaiClient) Name() string {
	if c.name != "" {
		return c.name
	}
	return "openai"
}

// ---- wire types ----

type oaiContentText struct {
	Type string `json:"type"` // "text"
	Text string `json:"text"`
}

type oaiContentImage struct {
	Type     string `json:"type"` // "image_url"
	ImageURL struct {
		URL string `json:"url"`
	} `json:"image_url"`
}

type oaiToolCallFn struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"` // JSON string
}

type oaiToolCall struct {
	ID        string          `json:"id"`
	Type      string          `json:"type"` // "function" or "openrouter:..."
	Function  *oaiToolCallFn  `json:"function,omitempty"`
	Custom    *oaiCustomCall  `json:"custom,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

type oaiCustomCall struct {
	Name  string `json:"name"`
	Input string `json:"input"`
}

type oaiCustomTool struct {
	Name        string            `json:"name"`
	Description string            `json:"description,omitempty"`
	Format      *customToolFormat `json:"format"`
}

type oaiMessage struct {
	Role       string        `json:"role"`
	Content    interface{}   `json:"content,omitempty"` // string or []block
	Name       string        `json:"name,omitempty"`
	ToolCalls  []oaiToolCall `json:"tool_calls,omitempty"`
	ToolCallID string        `json:"tool_call_id,omitempty"`
	Tools      []oaiTool     `json:"tools,omitempty"`
	// ReasoningContent carries the model's chain-of-thought summary
	// alongside an assistant tool-call message. Required by Kimi's
	// chat completions endpoint when thinking is enabled and the
	// assistant message contains a tool call; OpenAI ignores it.
	ReasoningContent string `json:"reasoning_content,omitempty"`
}

type oaiTool struct {
	Custom     *oaiCustomTool  `json:"custom,omitempty"`
	Type       string          `json:"type"` // "function" or "openrouter:..."
	Parameters json.RawMessage `json:"parameters,omitempty"`
	Function   *struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function,omitempty"`
}

type oaiStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type oaiRequest struct {
	Model            string            `json:"model"`
	Messages         []oaiMessage      `json:"messages"`
	Tools            []oaiTool         `json:"tools,omitempty"`
	ToolChoice       string            `json:"tool_choice,omitempty"`
	Stream           bool              `json:"stream"`
	StreamOptions    *oaiStreamOptions `json:"stream_options,omitempty"`
	Temperature      *float32          `json:"temperature,omitempty"`
	MaxTokens        *int              `json:"max_tokens,omitempty"`
	MaxCompletionTok *int              `json:"max_completion_tokens,omitempty"`
	ReasoningEffort  string            `json:"reasoning_effort,omitempty"`
	EnableThinking   *bool             `json:"enable_thinking,omitempty"`
	Thinking         *anthThinking     `json:"thinking,omitempty"`
	SessionID        string            `json:"session_id,omitempty"`
	MaxToolCalls     int               `json:"max_tool_calls,omitempty"`
}

// ---- request building ----

// modelMetadata keeps request building and stream parsing on the same catalog
// entry, including when provider discovery has not completed yet.
func (c *openaiClient) modelMetadata(id string) Model {
	if m, err := FindModel(c.Name(), id); err == nil {
		return m
	}
	if c.Name() == "cloudgpu" || c.Name() == "impact-relay" || c.Name() == "atlascloud" || c.Name() == "atlara" || c.Name() == "trustedrouter" {
		// Another provider's metadata does not describe this endpoint's
		// supported wire fields or limits.
		return Model{
			Provider: c.Name(), ID: id,
			ContextWindow: customDiscoveryContextWindow,
			MaxOutput:     customDiscoveryMaxOutput,
		}
	}
	if m, err := FindModel("", id); err == nil && !directMiniMaxM4(m) {
		return m
	}
	// Unknown local/custom models retain the shared client's defaults.
	return Model{ID: id, ContextWindow: 32768, MaxOutput: 8192}
}

func (c *openaiClient) buildRequest(req Request) (*oaiRequest, error) {
	m := c.modelMetadata(req.Model)
	reasoning := ClampReasoningForModel(m, req.Reasoning)
	out := &oaiRequest{
		Model:         req.Model,
		Stream:        true,
		StreamOptions: &oaiStreamOptions{IncludeUsage: true},
		Temperature:   req.Temperature,
	}
	if c.Name() == "openrouter" {
		if req.SessionID != "" {
			out.SessionID = req.SessionID
		}
		if req.MaxToolCalls > 0 {
			out.MaxToolCalls = req.MaxToolCalls
		}
	}

	if (c.Name() == "minimax" || c.Name() == "minimax-cn") && m.ID == "MiniMax-M3" {
		mode := "adaptive"
		if reasoning == "" {
			mode = "disabled"
		}
		out.Thinking = &anthThinking{Type: mode}
	}
	maxTok := req.MaxTokens
	if maxTok <= 0 {
		maxTok = m.MaxOutput
	}
	// Clamp max_tokens so output plus a minimum input reservation fits
	// within the context window. Some providers (OpenRouter) enforce
	// input + max_output <= context_length and reject requests where the
	// total exceeds it. Reserving headroom guarantees the system prompt,
	// first message, and tool definitions have room.
	//
	// The cap is derived from the context window, never from MaxOutput:
	// MaxOutput is already the output ceiling, so subtracting from it
	// would shrink every model's budget even when its output comfortably
	// fits the window. We only lower maxTok when ContextWindow - reserve
	// is actually tighter than the requested budget, which is exactly the
	// pathological case (e.g. a model whose MaxOutput equals its window).
	//
	// The reserve is proportional (window/8, capped at 4096) rather than a
	// flat 4096 so small-window models aren't over-penalized: a flat 4096
	// would halve gpt-4's 8192 budget, while window/8 reserves a sensible
	// 1024 there and still tops out at 4096 for large contexts.
	//
	// Some providers (OpenRouter) report inflated model-level context
	// windows (e.g. 1000000) while the serving provider enforces a much
	// tighter limit (e.g. 262144). Discovery already prefers the serving
	// provider's smaller context_length, so m.ContextWindow is the real
	// limit by the time we get here.
	if m.ContextWindow > 0 {
		reserve := m.ContextWindow / 8
		const maxReserve = 4096
		if reserve > maxReserve {
			reserve = maxReserve
		}
		clamped := m.ContextWindow - reserve
		if clamped < 1 {
			clamped = 1
		}
		if maxTok > clamped {
			maxTok = clamped
		}
	}
	if _, ok := qwenTokenPlans[c.Name()]; ok {
		if m.Reasoning {
			enabled := reasoning != ""
			out.EnableThinking = &enabled
			if enabled && len(qwenTokenPlanEfforts(m.ID)) > 0 {
				out.ReasoningEffort = reasoning
			}
		}
		if maxTok > 0 {
			out.MaxTokens = &maxTok
		}
	} else if m.Reasoning {
		if maxTok > 0 {
			out.MaxCompletionTok = &maxTok
		}
		effort := OpenAIReasoningEffort(reasoning)
		if c.Name() == "deepseek" && reasoning == "max" {
			effort = "max"
		}
		if usesAdaptiveThinking(m) {
			// Some gateways expose adaptive-thinking Anthropic models through
			// the OpenAI-compatible chat-completions wire. They accept the
			// same reasoning_effort knob, including the top "xhigh" tier;
			// don't clamp zot's "maximum" to "high" for those models.
			effort = OpenAICompatAnthropicEffort(reasoning)
		}
		if hasReasoningLevelOverride(m, req.Reasoning) {
			// Explicit model mappings describe the endpoint's actual effort
			// values and take precedence over conservative protocol defaults.
			effort = reasoning
		}
		if c.Name() == "yolo-auto" && effort == "minimum" {
			// The advertised wire value is minimal, not zot's UI spelling.
			effort = "minimal"
		}
		if miniMaxEffortModel(m) {
			effort = reasoning // Preserve xhigh/max; Flash does not accept none.
		} else if miniMaxTextID(m) == "minimax-m3" {
			effort = "" // M3 does not implement Flash's effort control.
		}
		if advertised, ok := m.ReasoningLevelMap[reasoning]; c.Name() == "impact-relay" && ok {
			// Use the wire value for the selected level, even after clamping.
			effort = advertised
		}
		if effort != "" {
			out.ReasoningEffort = effort
		}
	} else if maxTok > 0 {
		// Omit max_tokens when unknown (some discovered models don't
		// advertise an output cap) so the server applies its own default
		// instead of receiving an invalid max_tokens: 0.
		out.MaxTokens = &maxTok
	}

	if req.System != "" {
		out.Messages = append(out.Messages, oaiMessage{Role: "system", Content: req.System})
	}

	grammar := grammarTools(req.Tools, supportsGrammarTools(m, c.Name(), false))
	deferredMode := supportsDeferredTools(c.Name()) && isKimiDeferredModel(req.Model)
	toolByName := make(map[string]Tool, len(req.Tools))
	for _, t := range req.Tools {
		toolByName[t.Name] = t
	}
	activatedTools := activatedToolNames(req.Messages)

	// DeepSeek's chat-completions API rejects the multimodal content
	// schema (parts arrays containing image_url). Force every user/tool
	// message to a plain string and silently drop image blocks for
	// this provider so historical sessions with screenshots still replay.
	textOnly := c.name == "deepseek"

	req.Messages = RepairOrphanedToolResults(req.Messages)
	for msgIndex := 0; msgIndex < len(req.Messages); msgIndex++ {
		msg := req.Messages[msgIndex]
		addedToolNames := append([]string(nil), msg.AddedToolNames...)
		switch msg.Role {
		case RoleUser:
			content := buildOAIUserContent(msg.Content, textOnly)
			out.Messages = append(out.Messages, oaiMessage{Role: "user", Content: content})
		case RoleAssistant:
			am := oaiMessage{Role: "assistant"}
			var text strings.Builder
			var reasoning strings.Builder
			for _, b := range msg.Content {
				switch v := b.(type) {
				case TextBlock:
					if strings.TrimSpace(v.Text) == "" {
						continue
					}
					if text.Len() > 0 {
						text.WriteString("\n")
					}
					text.WriteString(v.Text)
				case ToolCallBlock:
					if v.Server {
						continue
					}
					if property, native := grammar[v.Name]; native {
						am.ToolCalls = append(am.ToolCalls, oaiToolCall{ID: v.ID, Type: "custom", Custom: &oaiCustomCall{Name: v.Name, Input: customToolInput(v.Arguments, property)}})
						continue
					}
					args := v.Arguments
					if len(args) == 0 || !json.Valid(args) {
						args = json.RawMessage("{}")
					}
					am.ToolCalls = append(am.ToolCalls, oaiToolCall{
						ID:   v.ID,
						Type: "function",
						Function: &oaiToolCallFn{
							Name:      v.Name,
							Arguments: string(args),
						},
					})
				case ReasoningBlock:
					if v.Summary != "" {
						if reasoning.Len() > 0 {
							reasoning.WriteString("\n")
						}
						reasoning.WriteString(v.Summary)
					}
				}
			}
			if text.Len() > 0 {
				am.Content = text.String()
			}
			if reasoning.Len() > 0 && len(am.ToolCalls) > 0 {
				am.ReasoningContent = reasoning.String()
			}
			// Kimi rejects assistant messages with neither visible text nor
			// tool calls ("assistant must not be empty"). This can happen when
			// a previous stream produced only reasoning_content, which zot keeps
			// internally for provider replay but cannot send back as standalone
			// assistant content on OpenAI-compatible chat-completions APIs.
			if am.Content == nil && len(am.ToolCalls) == 0 {
				continue
			}
			out.Messages = append(out.Messages, am)
		case RoleTool:
			// Chat Completions tool messages only carry text. Keep every
			// tool result paired with its call, then deliver any images in
			// one user message after the complete batch of tool results.
			// Strict OpenAI-compatible APIs reject image_url blocks on a
			// role=tool message.
			var images []Content
			groupEnd := msgIndex
			for groupEnd < len(req.Messages) && req.Messages[groupEnd].Role == RoleTool {
				toolMessage := req.Messages[groupEnd]
				if groupEnd > msgIndex {
					addedToolNames = append(addedToolNames, toolMessage.AddedToolNames...)
				}
				for _, b := range toolMessage.Content {
					if tr, ok := b.(ToolResultBlock); ok {
						content := buildOAIToolContent(tr.Content, tr.IsError, textOnly)
						out.Messages = append(out.Messages, oaiMessage{
							Role:       "tool",
							ToolCallID: tr.CallID,
							Content:    content,
						})
						if !textOnly {
							for _, inner := range tr.Content {
								if image, ok := inner.(ImageBlock); ok {
									images = append(images, image)
								}
							}
						}
					}
				}
				groupEnd++
			}
			// The built-in OpenAI client also persists this image mirror so
			// Responses-routed models can consume it. Reuse that next message
			// instead of sending the image twice.
			hasPersistedMirror := groupEnd < len(req.Messages) && isOpenAIToolImageMirror(req.Messages[groupEnd])
			if len(images) > 0 && !hasPersistedMirror {
				content := append([]Content{TextBlock{Text: "Tool output included the following image content:"}}, images...)
				out.Messages = append(out.Messages, oaiMessage{
					Role:    "user",
					Content: buildOAIContentBlocks(content, false),
				})
			}
			msgIndex = groupEnd - 1
		}
		if deferredMode {
			var loaded []oaiTool
			for _, name := range addedToolNames {
				if t, ok := toolByName[name]; ok && t.Deferred {
					loaded = append(loaded, makeOAITool(t))
				}
			}
			if len(loaded) > 0 {
				out.Messages = append(out.Messages, oaiMessage{Role: "system", Tools: loaded})
			}
		}
	}

	for _, t := range req.Tools {
		if t.Deferred && (deferredMode || !activatedTools[t.Name]) {
			continue
		}
		if _, native := grammar[t.Name]; native {
			out.Tools = append(out.Tools, oaiTool{Type: "custom", Custom: &oaiCustomTool{Name: t.Name, Description: t.Description, Format: grammarFormat(t)}})
		} else {
			out.Tools = append(out.Tools, makeOAITool(t))
		}
	}
	if len(out.Tools) > 0 {
		out.ToolChoice = "auto"
	}

	return out, nil
}

func isKimiDeferredModel(model string) bool {
	model = strings.ToLower(model)
	return model == "kimi-k3" || strings.HasSuffix(model, "/kimi-k3")
}

// supportsDeferredTools reports whether a provider speaks Moonshot's
// deferred-tools handshake, where a tool that becomes available mid-conversation
// is delivered on a system message carrying a `tools` array.
//
// That message is a Moonshot API extension, not OpenAI wire format: it has no
// content, which a strict chat-completions schema rejects outright. Gondola,
// which serves kimi-k3 on top of Venice, answers "messages.N: Invalid input"
// and the conversation cannot recover, because the injection is rebuilt from
// message history on every later turn. Providers outside this list take the
// standard path instead, where an activated deferred tool joins the top-level
// tools array.
func supportsDeferredTools(provider string) bool {
	return provider == "moonshotai" || provider == "moonshotai-cn"
}

func isOpenRouterServerToolType(typ string) bool {
	return strings.HasPrefix(typ, "openrouter:")
}

func makeOAITool(t Tool) oaiTool {
	if isOpenRouterServerToolType(t.Name) {
		return oaiTool{Type: t.Name, Parameters: t.Schema}
	}
	var tool oaiTool
	tool.Type = "function"
	tool.Function = &struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	}{
		Name:        t.Name,
		Description: t.Description,
		Parameters:  t.Schema,
	}
	return tool
}

func buildOAIUserContent(blocks []Content, textOnly bool) interface{} {
	hasImage := false
	for _, b := range blocks {
		if _, ok := b.(ImageBlock); ok {
			hasImage = true
			break
		}
	}
	if textOnly || !hasImage {
		var sb strings.Builder
		for _, b := range blocks {
			if tb, ok := b.(TextBlock); ok {
				if sb.Len() > 0 {
					sb.WriteString("\n")
				}
				sb.WriteString(tb.Text)
			}
		}
		return sb.String()
	}
	return buildOAIContentBlocks(blocks, false)
}

func buildOAIToolContent(blocks []Content, isError, textOnly bool) string {
	var sb strings.Builder
	hasImage := false
	for _, b := range blocks {
		switch v := b.(type) {
		case TextBlock:
			if sb.Len() > 0 {
				sb.WriteString("\n")
			}
			sb.WriteString(v.Text)
		case ImageBlock:
			hasImage = true
		}
	}
	if sb.Len() == 0 && hasImage && !textOnly {
		sb.WriteString("(see attached image)")
	}
	if isError && sb.Len() > 0 {
		sb.WriteString(" [error]")
	}
	return sb.String()
}

func isOpenAIToolImageMirror(msg Message) bool {
	if msg.Role != RoleUser || len(msg.Content) < 2 {
		return false
	}
	text, ok := msg.Content[0].(TextBlock)
	if !ok || text.Text != "Tool output included the following image content:" {
		return false
	}
	for _, content := range msg.Content[1:] {
		if _, ok := content.(ImageBlock); ok {
			return true
		}
	}
	return false
}

func buildOAIContentBlocks(blocks []Content, isError bool) []interface{} {
	var arr []interface{}
	for _, b := range blocks {
		switch v := b.(type) {
		case TextBlock:
			arr = append(arr, oaiContentText{Type: "text", Text: v.Text})
		case ImageBlock:
			var img oaiContentImage
			img.Type = "image_url"
			img.ImageURL.URL = "data:" + v.MimeType + ";base64," + base64.StdEncoding.EncodeToString(v.Data)
			arr = append(arr, img)
		}
	}
	if isError {
		arr = append(arr, oaiContentText{Type: "text", Text: "[error]"})
	}
	return arr
}

// ---- streaming ----

func (c *openaiClient) chatCompletionsURL() string {
	if c.chatCompletionsPath != "" {
		return strings.TrimRight(c.baseURL, "/") + "/" + strings.TrimLeft(c.chatCompletionsPath, "/")
	}
	return chatCompletionsURL(c.baseURL)
}

func (c *openaiClient) Stream(ctx context.Context, req Request) (<-chan Event, error) {
	endpoint := c.chatCompletionsURL()
	wire, err := c.buildRequest(req)
	if err != nil {
		return nil, err
	}
	body, err := json.Marshal(wire)
	if err != nil {
		return nil, err
	}
	newReq := func() (*http.Request, error) {
		httpReq, err := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		httpReq.Header.Set("content-type", "application/json")
		httpReq.Header.Set("accept", "text/event-stream")
		if c.apiKey != "" {
			httpReq.Header.Set("authorization", "Bearer "+c.apiKey)
		}
		for k, v := range c.headers {
			httpReq.Header.Set(k, v)
		}
		setOpenCodeSessionHeader(httpReq, c.Name(), req.SessionID)
		c.setAttributionHeaders(httpReq)
		return httpReq, nil
	}

	var resp *http.Response
	for attempt := 0; ; attempt++ {
		resp, err = doStreamWithRetry(ctx, c.http, newReq)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.Name(), err)
		}
		if resp.StatusCode == http.StatusOK {
			break
		}
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		// LM Studio and other local APIs can reject valid PNG/WebP data
		// URLs as invalid base64. Retry this specific pre-stream rejection
		// once with actual JPEG bytes, including images from old sessions.
		if attempt == 0 && ctx.Err() == nil && resp.StatusCode == http.StatusBadRequest &&
			strings.Contains(string(b), "'url' field must be a base64 encoded image") && wire.retryImagesAsJPEG() {
			body, err = json.Marshal(wire)
			if err != nil {
				return nil, err
			}
			continue
		}
		return nil, fmt.Errorf("%s: http %d: %s", c.Name(), resp.StatusCode, strings.TrimSpace(string(b)))
	}

	out := make(chan Event, 16)
	go c.runStream(ctx, resp, req, out)
	return out, nil
}

func (c *openaiClient) runStream(ctx context.Context, resp *http.Response, req Request, out chan<- Event) {
	defer close(out)
	defer resp.Body.Close()

	model := c.modelMetadata(req.Model)
	grammar := grammarTools(req.Tools, supportsGrammarTools(model, c.Name(), false))
	out <- EventStart{Model: req.Model, Provider: c.Name()}

	raw := make(chan sseEvent, 16)
	go readSSE(resp.Body, raw)

	// Interleaved block tracking: text and tool_calls preserve their
	// emission order so the assistant message renders in the same order
	// the model produced it. The builder fires one kind of block at a
	// time — incoming text deltas after a tool_call split into a fresh
	// text block; subsequent tool_calls each get their own slot.
	type blockEntry struct {
		kind      string // "text" | "tool_use"
		textBuf   strings.Builder
		toolID    string
		toolName  string
		toolArgs  strings.Builder
		custom    *customInputBuffer
		announced bool
		server    bool
	}
	var (
		blocks       []*blockEntry
		currentText  *blockEntry             // most-recent text block, nil if none
		toolByIdx    = map[int]*blockEntry{} // openai tool_call index -> block
		reasoningBuf strings.Builder
		usage        Usage
		stop         StopReason = StopEnd
		finalErr     error
	)

	appendText := func(delta string) {
		if currentText == nil {
			currentText = &blockEntry{kind: "text"}
			blocks = append(blocks, currentText)
		}
		currentText.textBuf.WriteString(delta)
	}

	getOrCreateTool := func(idx int) *blockEntry {
		if t, ok := toolByIdx[idx]; ok {
			return t
		}
		t := &blockEntry{kind: "tool_use"}
		toolByIdx[idx] = t
		blocks = append(blocks, t)
		// A new tool block breaks the current text block. Subsequent text
		// deltas will start a fresh text block after this tool.
		currentText = nil
		return t
	}

	assembleMsg := func() Message {
		content := []Content{}
		for _, b := range blocks {
			switch b.kind {
			case "text":
				if b.textBuf.Len() > 0 {
					content = append(content, TextBlock{Text: b.textBuf.String()})
				}
			case "tool_use":
				args := b.toolArgs.String()
				if b.custom != nil {
					args = string(b.custom.arguments())
				}
				if args == "" || !json.Valid([]byte(args)) {
					args = "{}"
				}
				content = append(content, ToolCallBlock{
					ID: b.toolID, Name: b.toolName, Arguments: json.RawMessage(args), Server: b.server,
				})
			}
		}
		if reasoningBuf.Len() > 0 {
			content = append(content, ReasoningBlock{Summary: reasoningBuf.String()})
		}
		return Message{Role: RoleAssistant, Content: content, Time: time.Now()}
	}

	sendDone := func() {
		usage.CostUSD = ComputeCost(model, usage)
		out <- EventUsage{Usage: usage}
		out <- EventDone{Stop: stop, Err: finalErr, Message: assembleMsg()}
	}

	for {
		select {
		case <-ctx.Done():
			stop = StopAborted
			finalErr = ctx.Err()
			sendDone()
			return
		case ev, ok := <-raw:
			if !ok {
				sendDone()
				return
			}
			if ev.Data == "[DONE]" {
				sendDone()
				return
			}
			var chunk struct {
				Choices []struct {
					Index int `json:"index"`
					Delta struct {
						Content          string `json:"content"`
						ReasoningContent string `json:"reasoning_content"`
						ToolCalls        []struct {
							Index     int             `json:"index"`
							ID        string          `json:"id"`
							Type      string          `json:"type"`
							Name      string          `json:"name"`
							Arguments json.RawMessage `json:"arguments"`
							Custom    *oaiCustomCall  `json:"custom"`
							Function  struct {
								Name      string `json:"name"`
								Arguments string `json:"arguments"`
							} `json:"function"`
						} `json:"tool_calls"`
					} `json:"delta"`
					FinishReason string `json:"finish_reason"`
				} `json:"choices"`
				Usage *struct {
					PromptTokens        int `json:"prompt_tokens"`
					CompletionTokens    int `json:"completion_tokens"`
					PromptTokensDetails struct {
						CachedTokens int `json:"cached_tokens"`
					} `json:"prompt_tokens_details"`
					CompletionTokensDetails *struct {
						ReasoningTokens int `json:"reasoning_tokens"`
					} `json:"completion_tokens_details"`
				} `json:"usage"`
				Error *struct {
					Message string `json:"message"`
					Type    string `json:"type"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(ev.Data), &chunk); err != nil {
				continue
			}
			if chunk.Error != nil {
				stop = StopError
				finalErr = fmt.Errorf("openai: %s", chunk.Error.Message)
				sendDone()
				return
			}
			if chunk.Usage != nil {
				usage.InputTokens = chunk.Usage.PromptTokens - chunk.Usage.PromptTokensDetails.CachedTokens
				if usage.InputTokens < 0 {
					usage.InputTokens = chunk.Usage.PromptTokens
				}
				usage.OutputTokens = chunk.Usage.CompletionTokens
				usage.CacheReadTokens = chunk.Usage.PromptTokensDetails.CachedTokens
				if details := chunk.Usage.CompletionTokensDetails; details != nil {
					usage.ReasoningTokens = details.ReasoningTokens
					usage.ReasoningTokensKnown = true
				}
			}
			for _, ch := range chunk.Choices {
				if ch.Delta.ReasoningContent != "" {
					reasoningBuf.WriteString(ch.Delta.ReasoningContent)
					out <- EventReasoningDelta{Delta: ch.Delta.ReasoningContent}
				}
				if ch.Delta.Content != "" {
					appendText(ch.Delta.Content)
					out <- EventTextDelta{Delta: ch.Delta.Content}
				}
				for _, tc := range ch.Delta.ToolCalls {
					t := getOrCreateTool(tc.Index)
					if tc.ID != "" {
						t.toolID = tc.ID
					}
					if isOpenRouterServerToolType(tc.Type) {
						t.server = true
						if tc.Name != "" {
							t.toolName = tc.Name
						} else if t.toolName == "" {
							t.toolName = tc.Type
						}
						if len(tc.Arguments) > 0 {
							t.toolArgs.Write(tc.Arguments)
						}
					}
					if tc.Function.Name != "" {
						t.toolName = tc.Function.Name
						if isOpenRouterServerToolType(tc.Function.Name) {
							t.server = true
						}
					}
					if tc.Custom != nil {
						if tc.Custom.Name != "" {
							t.toolName = tc.Custom.Name
						}
						if t.custom == nil {
							property := grammar[t.toolName]
							if property == "" {
								property = "input"
							}
							t.custom = &customInputBuffer{property: property}
						}
					}
					if !t.announced && t.toolID != "" && t.toolName != "" {
						t.announced = true
						out <- EventToolStart{ID: t.toolID, Name: t.toolName}
					}
					if tc.Custom != nil && t.custom != nil {
						delta := t.custom.append(tc.Custom.Input, false)
						if t.announced && delta != "" {
							out <- EventToolArgs{ID: t.toolID, Delta: delta}
						}
					}
					if tc.Function.Arguments != "" {
						t.toolArgs.WriteString(tc.Function.Arguments)
						if t.announced {
							out <- EventToolArgs{ID: t.toolID, Delta: tc.Function.Arguments}
						}
					}
				}
				switch ch.FinishReason {
				case "stop":
					stop = StopEnd
				case "length":
					stop = StopLength
				case "tool_calls", "function_call":
					stop = StopToolUse
					hasClientTool := false
					for _, b := range blocks {
						if b.kind == "tool_use" && b.announced {
							if b.custom != nil {
								if delta := b.custom.finish(nil); delta != "" {
									out <- EventToolArgs{ID: b.toolID, Delta: delta}
								}
							}
							out <- EventToolEnd{ID: b.toolID}
							if !b.server {
								hasClientTool = true
							}
						}
					}
					if !hasClientTool {
						// OpenRouter executed every tool server-side; the
						// client must not send tool_result messages.
						stop = StopEnd
					}
				}
			}
		}
	}
}
