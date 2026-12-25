# zot providers

zot ships with built-in providers and a model catalog. You can select models
with `/model`, list them with `zot --list-models`, and add private models in
`$ZOT_HOME/models.json`.

## HTTP proxy

Set one global proxy for zot-managed HTTP and HTTPS traffic with the `http_proxy` key in `$ZOT_HOME/config.json`:

```json
{
  "http_proxy": "http://127.0.0.1:7890"
}
```

zot applies this setting at startup. Existing `HTTP_PROXY`, `HTTPS_PROXY`, `http_proxy`, and `https_proxy` environment variables take precedence for their corresponding protocol. Standard `NO_PROXY` and `no_proxy` bypass lists remain effective. Restart zot after changing the setting.

`config.json` is not a credential store. If the proxy URL contains a username or password, prefer setting the proxy environment variables in a protected shell or service configuration rather than saving those credentials in `config.json`.

## Login methods

Use `/login` in interactive mode. Type in either provider picker to filter the list by provider ID or display name.

- `api key`: accepts a key directly in a masked terminal input, validates it where supported, and saves it in `$ZOT_HOME/auth.json`. No browser or local web server is required.
- `subscription`: stores OAuth credentials for subscription-backed providers.

If no agent is active and no provider, model, or connection override was specified, a successful `/login` to a custom provider starts an agent with that provider's default model. Logging in does not switch the model in an active session.

Use `/logout` to choose stored credentials to remove, or `/logout <provider>` to remove a specific provider's credentials. This also works for custom providers removed from `models.json`. Use `/logout all` to remove all stored provider credentials, including custom providers.

Some providers need more than a single pasted key. For those providers,
`/login` shows setup instructions instead of accepting a generic API key.
llama.cpp and LM Studio ask for a server URL and an optional masked key.

### Headless and SSH authentication

API-key login works directly over SSH: run `zot`, enter `/login`, choose
`api key`, select a provider, and paste the key into the hidden input.
Enter validates and saves the key. Esc or Ctrl+C cancels pending validation.
The input is cleared after submission or cancellation. Existing credentials
are retained if validation fails. Providers without a supported probe,
including configured custom providers, save the key without remote validation.

For a terminal-only setup without starting the TUI:

```bash
zot auth set anthropic
```

The command reads the key without echoing it. In scripts, use explicit stdin
input instead of putting the secret in arguments or shell history:

```bash
zot auth set anthropic --stdin < /path/to/protected-api-key.txt
op read op://Work/OpenAI/credential | zot auth set openai --stdin
```

`--stdin` requires redirected input and reads until EOF, with a 64 KiB limit.
Whitespace around the key is removed. Empty keys, embedded newlines, and NUL
bytes are rejected. Both forms use the same validation and credential store
as `/login`. The command exits nonzero on failure and does not print the key.
It replaces any stored command-backed key for that provider. Credential files
use mode 0600 on platforms that support Unix permissions. Custom providers
must be configured in `$ZOT_HOME/models.json` first. This command stores only
the key, not AWS profiles, server URLs, project IDs, or account settings.
Run `zot auth --help` for usage.

Subscription flows depend on the provider:

- **Anthropic:** choose `copy code (headless / SSH)` to use the hosted
  copy-code page without a local callback server. Open the authorization link
  on your own computer and paste the returned code into zot.
- **OpenAI/Codex:** use the browser authorization link on your own computer.
  If the final localhost page fails to load, copy the full redirect URL from
  the address bar and paste it into the same zot login dialog. This completes
  the original transaction, including its PKCE and state checks. The callback
  port must still be available on the host running zot.
- **Kimi, xAI, GitHub Copilot:** use their device-code flows. Complete approval
  on another device while zot waits, with no loopback tunnel needed.

Browser callback flows already have fixed ports: Anthropic uses `53692` and
OpenAI/Codex uses `1455`. If you prefer callback forwarding, establish the
appropriate tunnel from your own computer before starting login:

```bash
ssh -L 53692:localhost:53692 user@host
ssh -L 1455:localhost:1455 user@host
```

Use only the tunnel for the provider you are signing into, then run zot on
that host. No `--auth-port` flag is needed or provided. OAuth redirect ports
are part of the provider's registered client configuration and cannot be
changed arbitrarily. Authorization links, codes, and redirect URLs are
sensitive. Do not share them or reuse them in a different login transaction.

### Command-backed API keys

A provider can obtain its API key from a password manager or another local program. Configure this directly in `$ZOT_HOME/auth.json`:

```json
{
  "openai": {
    "api_key_command": {
      "program": "op",
      "args": ["read", "op://Work/OpenAI/credential"],
      "timeout_ms": 120000
    }
  }
}
```

Custom provider credentials use the same object under `additional_api_key_creds`:

```json
{
  "additional_api_key_creds": {
    "my-company": {
      "api_key_command": {
        "program": "secret-tool",
        "args": ["read", "my-company-api-key"]
      }
    }
  }
}
```

The program is started directly rather than through a shell. The timeout defaults to 120 seconds. It must write one non-empty line to stdout, with no more than 64 KiB of output. Trailing CR/LF characters are removed. Successful results stay only in process memory and are reused until zot exits.

Command-backed credentials count as logged in without being executed. zot materializes one only when selecting that provider; background model discovery skips it. `/login` with a normal key replaces the command, while `/logout` clears it. Because `auth.json` can cause program execution, keep it user-writable only and do not use files from untrusted sources.

Setup-instruction providers:

- Amazon Bedrock
- Google Vertex AI
- Cloudflare Workers AI
- Cloudflare AI Gateway
- Azure OpenAI Responses

## Subscription providers

These providers support subscription login:

| Provider | Notes |
| --- | --- |
| Anthropic | Claude Pro/Max OAuth credentials. |
| OpenAI Codex | ChatGPT Plus/Pro Codex subscription route. Separate from the OpenAI API-key provider. |
| Kimi | Kimi subscription login. |
| xAI | SuperGrok or X Premium device-code login. The browser URL is prefilled with the device code. |
| GitHub Copilot | GitHub Copilot token flow. |

OAuth tokens are stored in `$ZOT_HOME/auth.json` and refreshed when refresh is
available.

## GitHub Copilot model availability

The built-in Copilot catalog excludes retired models and utility-only models
that are not selectable for chat. The default is `claude-sonnet-5`.
Availability still depends on your plan and organization policies. At startup,
zot queries Copilot's authenticated `/models` endpoint in the background and
filters the runtime catalog using picker visibility, policy state, and tool-call
support. Individual accounts with no eligible picker entries can fall back to
explicitly enabled model policies; other account types cannot. zot never enables
policies automatically.

Account availability stays in memory, not the shared model cache. Until discovery
succeeds, the static catalog remains visible; failed refreshes retain the previous
snapshot. Command-backed credentials are not executed for background discovery.
Restart zot after changing accounts to refresh the snapshot. This filter is a
selection aid, not an authorization boundary. The website displays the public
catalog, not any individual account's availability.

Claude uses the Anthropic Messages API with Copilot Bearer authentication, without
Claude Code identity injection. GPT, Grok, and MAI use Responses. Gemini and Kimi
use Chat Completions without `reasoning_effort`; their reasoning is managed by the
endpoint. All three routes send user/agent initiator metadata and image-request
headers where appropriate.

The catalog includes 33 public chat models: Claude
Fable 5/5.1, Haiku 4.5, Opus 4.7/4.8/4.8 Fast/5/5.5, Sonnet 5, Gemini
3.5/3.6/3.7/3.8 Flash and Gemini 4 Argon, GPT-5 mini, GPT-5.3-Codex, GPT-5.4/5.4 mini/5.5,
GPT-5.6 Luna/Sol/Terra, GPT-6 Astra/Luna/Sol, GPT-6.1 Sol/Terra, Grok 4.5/4.6, Kimi K2.7 Code/K3,
and MAI-Code-1-Flash/1.1-Flash.
MAI-Code-1-Flash uses the public picker ID
`mai-code-1-flash-picker` and is scheduled to retire on September 10, 2026.

Internal search, execution, and compaction models are not chat choices.
GPT-5.4 nano is excluded because GitHub offers it in the Codex VS Code
extension, not Copilot Chat. New entries use Copilot-specific limits and token
prices from [models.dev](https://models.dev); these are not a quote for your
subscription bill. Existing zero-priced entries do not imply unlimited free use.

The new choices use IDs `gemini-4-argon`, `gpt-6.1-sol`, and
`gpt-6.1-terra`, for example:

```bash
zot --provider github-copilot --model gemini-4-argon
```

Gemini 4 Argon uses Chat Completions with endpoint-managed reasoning.
Its bundled API context/output limits are 1,048,576/65,536 tokens,
from models.dev. Copilot CLI may display a smaller usable context budget.
All choices remain subject to account availability and policy.

MAI-Code-2 previews are not bundled because their Copilot limits and pricing
have not been verified. Add an entry through `$ZOT_HOME/models.json` only
with metadata verified for your account rather than predecessor defaults.

Claude Fable models have different data-retention terms: Anthropic retains
prompts and outputs by default for safety classifiers. Eligible enterprises
can request a time-limited zero-data-retention exception from GitHub; enabling
a model does not itself grant that exception. Review
[GitHub's model availability and data-retention notes](https://docs.github.com/en/copilot/reference/ai-models/supported-models)
before using Fable with sensitive data.

Sonnet 4.6 is also excluded from the general catalog: GitHub retired it on
September 1, 2026, except for individual annual Copilot Pro and Pro+ subscribers.
Eligible subscribers can add it through `$ZOT_HOME/models.json`.
See [GitHub's model retirement history and plan exceptions](https://docs.github.com/en/copilot/reference/ai-models/supported-models#model-retirement-history).

## Claude Opus 5.6 and Sonnet 5.6

Select either model on the direct Anthropic provider:

```bash
zot --provider anthropic --model claude-opus-5-6 --reasoning max
zot --provider anthropic --model claude-sonnet-5-6 --reasoning high
```

Both models support a 1,000,000-token context window and up to 128,000 output
tokens. Adaptive thinking is always on, with `low`, `medium`, `high`, `xhigh`,
and `max` effort levels. An unset effort, `off`, or `minimum` uses `low`.
Temperature is not sent. The default Anthropic model remains Sonnet 5.5.

## Claude Fable 5.2

Select the bundled Anthropic model with:

```bash
zot --provider anthropic --model claude-fable-5-2
```

Claude Fable 5.2 accepts text and images, has a 1,000,000-token context
window, and supports up to 128,000 output tokens. Prices per million tokens
are $8 input, $40 output, $0.20 cache reads, and $10 cache writes.

Thinking is always adaptive. Available effort levels are `low`, `medium`,
`high`, `xhigh`, and `max`. Off and minimum settings resolve to low.
Anthropic Messages requests send effort in a trailing system message with
the required output-config and thinking-binding beta headers. Top-level
effort stays fixed at low. Signed Claude thinking blocks are not replayed,
and historical effort settings are not persisted. API-key and subscription
OAuth requests use the same model configuration, subject to account access.
Server-side fallback to a different model is not requested.

## GPT-6 models

Select `gpt-6-astra`, `gpt-6-sol`, or `gpt-6-luna` with provider `openai`,
`openai-responses`, `openai-codex`, or `github-copilot`, for example:

```bash
zot --provider github-copilot --model gpt-6-sol
```

All three use the Responses API, accept image input, support `low`, `medium`,
`high`, `xhigh`, and `max` reasoning, and allow up to 128,000 output tokens.
OpenAI API-key and Codex subscription entries use a 272,000-token context
window. Copilot uses 1,050,000 tokens for Astra and 1,000,000 tokens for Sol
and Luna. Standard per-million-token prices are $10 input and $50 output for
Astra, $2 input and $10 output for Sol, and $0.10 input and $0.50 output for
Luna. Prompts above 272,000 tokens use each model's long-context price tier.
Subscription access depends on your plan, rollout, and organization policy.
Catalog availability does not grant access.

GPT-6.1 Sol (`gpt-6.1-sol`) is available in zot with `openai`,
`openai-responses`, `openai-codex`, and `github-copilot`, subject to account access
and Copilot model policy. It uses the Responses API, supports `low` through
`max` reasoning and up to 128,000 output tokens. The context window is 272,000
tokens for API-key providers, 500,000 for Codex, and 1,050,000 for Copilot.
Standard per-million-token prices are $2 input, $10 output, $0.10 cache reads,
and $2.50 cache writes. Prompts above 272,000 input tokens use the long-context
price tier. Copilot's `/model` picker only shows models enabled in the account's
model listing.

GPT-6.1 Terra (`gpt-6.1-terra`) is available with `openai`, `openai-responses`,
`openai-codex`, `azure-openai-responses`, and `github-copilot`, subject to account,
deployment, and Copilot model policy access. It uses Responses with a
272,000-token context window for API-key providers, 500,000 for Codex, and
1,050,000 for Copilot, and up to 128,000 output tokens. Reasoning supports
`off` (sent as `none`) and `low` through `max`. Standard per-million-token prices
are $1 input, $5 output, $0.05 cache reads, and $1.25 cache writes; above
272,000 input tokens these become $2, $7.50, $0.10, and $2.50. These are
API-equivalent estimates, not Copilot subscription invoices. Copilot's `/model`
picker only shows it when enabled in the account's model listing.

```bash
zot --provider github-copilot --model gpt-6.1-terra
```

## GPT-6.2 models

Select `gpt-6.2-sol` or `gpt-6.2-astra` with `openai`, `openai-responses`,
`openai-codex`, or `azure-openai-responses`, subject to account or deployment
access:

```bash
zot --provider openai-codex --model gpt-6.2-sol
zot --provider openai --model gpt-6.2-astra
```

Both use the Responses API, accept text and images, and allow up to 128,000
output tokens. Reasoning supports `low`, `medium`, `high`, `xhigh`, and `max`.
Reasoning cannot be disabled, so `off` and `minimum` are clamped to `low`.
Existing provider defaults are unchanged.

OpenAI API-key entries use a 272,000-token context window. Codex uses 500,000
for Sol and 272,000 for Astra. Azure entries use 1,050,000 tokens.
Standard prices in USD per million tokens are:

| Model | Input | Output | Cache read | Cache write |
|---|---|---|---|---|
| GPT-6.2 Sol | $2 | $10 | $0.10 | $2.50 |
| GPT-6.2 Astra | $8 | $40 | $0.40 | $10 |

Above 272,000 input tokens, input and cache prices double and output prices
increase by 50 percent. Subscription prices are API-equivalent estimates,
not subscription invoices. Catalog availability does not grant model access.

## GPT-6.3 Astra

Select `gpt-6.3-astra` with `openai`, `openai-responses`, `openai-codex`, or
`azure-openai-responses`, subject to account or deployment access.

```bash
zot --provider openai-codex --model gpt-6.3-astra --reasoning max
```

Astra accepts text and images over the Responses API. Zot uses a 272,000-token
context window and a 128,000-token output limit. Choose `low`, `medium`, `high`,
`xhigh`, or `max` with `--reasoning`, `/reasoning`, or `/settings`. The model
requires reasoning, so `off` and `minimum` resolve to `low`. `max` is sent as a
native effort level. Changes take effect on the next request.

Standard prices per million tokens are $8 input, $40 output, $0.40 cache reads,
and $10 cache writes. Above 272,000 input tokens, input and cache prices double
and output prices increase by 50 percent. Existing provider defaults are unchanged.

## API-key providers

These providers can use environment variables. Simple API-key providers can
also be configured through `/login`. Providers that require extra cloud setup
show instructions and should be configured with environment variables.

| Provider | Environment variable | Stored key |
| --- | --- | --- |
| Anthropic | `ANTHROPIC_API_KEY` | `anthropic` |
| OpenAI | `OPENAI_API_KEY` | `openai` |
| OpenAI Responses | `OPENAI_API_KEY` | `openai-responses` |
| Kimi | `KIMI_API_KEY` or `MOONSHOT_API_KEY` | `kimi` |
| Google Gemini (default model: `gemini-3.1-flash-lite`) | `GEMINI_API_KEY` or `GOOGLE_API_KEY` | `google` |
| DeepSeek | `DEEPSEEK_API_KEY` | `deepseek` |
| Moonshot AI | `MOONSHOT_API_KEY` | `moonshotai` |
| Moonshot AI China | `MOONSHOT_API_KEY` | `moonshotai-cn` |
| Qwen Token Plan Team | `QWEN_TOKEN_PLAN_TEAM_API_KEY` or `QWEN_TOKEN_PLAN_API_KEY` | `qwen-token-plan` |
| Qwen Token Plan Team CN | `QWEN_TOKEN_PLAN_TEAM_CN_API_KEY` or `QWEN_TOKEN_PLAN_CN_API_KEY` | `qwen-token-plan-cn` |
| Qwen Token Plan Individual | `QWEN_TOKEN_PLAN_INDIVIDUAL_API_KEY` or `QWEN_TOKEN_PLAN_API_KEY` | `qwen-token-plan-individual` |
| Qwen Token Plan Individual CN | `QWEN_TOKEN_PLAN_INDIVIDUAL_CN_API_KEY` or `QWEN_TOKEN_PLAN_CN_API_KEY` | `qwen-token-plan-individual-cn` |
| Groq | `GROQ_API_KEY` | `groq` |
| xAI | `XAI_API_KEY` | `xai` |
| Cerebras | `CEREBRAS_API_KEY` | `cerebras` |
| Together AI | `TOGETHER_API_KEY` | `together` |
| Hugging Face | `HF_TOKEN` | `huggingface` |
| OpenRouter | `OPENROUTER_API_KEY` | `openrouter` |
| Gondola | `GONDOLA_API_KEY` | `gondola` |
| Yolo-Auto | `YOLO_AUTO_API_KEY` | `yolo-auto` |
| Cheaper Inference | `CHEAPER_INFERENCE_API_KEY` | `cheaperinference` |
| Opper | `OPPER_API_KEY` | `opper` |
| Runcrate | `RUNCRATE_API_KEY` | `runcrate` |
| CloudGPU | `CLOUDGPU_API_KEY` | `cloudgpu` |
| MartLLM | `MARTLLM_API_KEY` | `martllm` |
| Impact Relay | `IMPACT_RELAY_API_KEY` | `impact-relay` |
| Atlas Cloud | `ATLASCLOUD_API_KEY` | `atlascloud` |
| Atlara | `ATLARA_API_KEY` | `atlara` |
| TrustedRouter | `TRUSTEDROUTER_API_KEY` | `trustedrouter` |
| Mistral | `MISTRAL_API_KEY` | `mistral` |
| ZAI | `ZAI_API_KEY` | `zai` |
| Xiaomi MiMo | `XIAOMI_API_KEY` | `xiaomi` |
| Xiaomi Token Plan Amsterdam | `XIAOMI_TOKEN_PLAN_AMS_API_KEY` | `xiaomi-token-plan-ams` |
| Xiaomi Token Plan China | `XIAOMI_TOKEN_PLAN_CN_API_KEY` | `xiaomi-token-plan-cn` |
| Xiaomi Token Plan Singapore | `XIAOMI_TOKEN_PLAN_SGP_API_KEY` | `xiaomi-token-plan-sgp` |
| MiniMax | `MINIMAX_API_KEY` | `minimax` |
| MiniMax China | `MINIMAX_CN_API_KEY` or `MINIMAX_API_KEY` | `minimax-cn` |
| Fireworks | `FIREWORKS_API_KEY` | `fireworks` |
| Vercel AI Gateway | `AI_GATEWAY_API_KEY` | `vercel-ai-gateway` |
| OpenCode Zen | `OPENCODE_API_KEY` | `opencode` |
| OpenCode Go | `OPENCODE_API_KEY` | `opencode-go` |
| GitHub Copilot token | `COPILOT_GITHUB_TOKEN` or `GITHUB_COPILOT_TOKEN` | `github-copilot` |
| Cloudflare Workers AI | `CLOUDFLARE_API_KEY` | `cloudflare-workers-ai` |
| Cloudflare AI Gateway | `CLOUDFLARE_API_KEY` | `cloudflare-ai-gateway` |
| Azure OpenAI Responses | `AZURE_OPENAI_API_KEY` | `azure-openai-responses` |

xAI supports `grok-4.6` and `grok-4.7` through the Responses API:

```sh
zot --provider xai --model grok-4.7 -p "hello"
```

Both have a 500,000-token context window, text and image input, and reasoning
levels `low`, `medium`, `high`, and `xhigh`. An unset or off reasoning setting
omits the effort parameter and leaves xAI's default (`high`) in effect.
Cost estimates use direct xAI pricing: $2 input, $6 output, and $0.50 cached
input per million tokens below 200,000 prompt tokens. At or above 200,000
prompt tokens, all three rates double. No maximum output limit is recorded
because xAI's model pages do not publish one, so output length is left to the
API. Gateway limits and pricing are separate.

The xAI default remains `grok-4.5`, and older catalog IDs remain available.
With an API key or OAuth credential, background catalog refresh queries
`https://api.x.ai/v1/models` and adds chat model IDs and aliases to `/model`.
Image generation, video, audio, and embedding models are excluded. Discovery
reads published context lengths, token prices, long-context tiers, and reasoning
capabilities. Known catalog metadata fills fields omitted by the endpoint.
For new models without context metadata, zot uses a conservative 32,768-token
estimate. Unpublished output limits stay unset. Unknown prices and capabilities
are not inferred from other providers. Explicit
[custom model configuration](#custom-providers-and-models) overrides discovery.

xAI discovery runs even when the six-hour shared catalog cache is fresh. The
last discovered metadata is cached for startup resolution, but failed refreshes
or logout remove credential-scoped discovered entries, leaving built-in models
as the offline fallback. Providers disabled in configuration are not queried,
and background discovery never executes `api_key_command` credentials. OAuth
accounts whose tokens cannot list models still work with the offline catalog.

Explicit and saved xAI model IDs are preserved before discovery completes,
including unlisted IDs. Unlisted models use Responses with the conservative
context estimate, no invented output limit, and the API's default reasoning.
The API validates these IDs, so typos produce an API error rather than silently
switching to a different model. Cloud discovery is asynchronous, so one-shot
model-list exports may not include newly discovered models yet.

MiniMax defaults to `MiniMax-M3.1-Flash` in both direct regions, with
`MiniMax-M4` and `MiniMax-M3` also available. Saved legacy model IDs and
explicit `models.json` entries still resolve. Flash and direct M4 always use
adaptive thinking with effort levels `low`, `medium`, `high`, `xhigh`, and
`max`.
An off or unset setting uses `max`, subject to explicit `reasoningLevelMap`
overrides. M3 retains its separate on/off behavior. MiniMax thinking blocks
are preserved for MiniMax replay, but omitted when switching to OpenAI
Responses, Codex, or Gemini because their reasoning metadata is incompatible.
The verified gateway Flash IDs are `minimax/minimax-m3.1-flash:free` on
OpenRouter and `minimax-m3.1-flash-free` on OpenCode Zen. Other gateway
MiniMax choices are limited to M3 where available; unrelated models remain
unchanged. Gateway limits follow each gateway's catalog.

OpenCode Zen routes catalog models through Chat Completions or Responses.
OpenCode Go also supports Anthropic Messages models. Every Go wire sends
`x-opencode-session` with a stable conversation ID. With `--no-session`, zot
uses an in-memory ID without reading or writing a session file. Model switches
preserve that ID within the same conversation.

For OpenCode Go base URL overrides, Chat Completions and Responses use the
supplied OpenAI API root. Anthropic Messages uses its sibling `/anthropic`
root, replacing a trailing `/openai/v1` or `/v1`. The legacy `/zen/go/v1`
root maps to `/inference/go/anthropic` on the same host.

Go cost estimates include the published long-context pricing tiers for Claude
Haiku 5.5, GPT 6 Luna, Grok 4.7, and Qwen3.7 Plus. DeepSeek estimates use
off-peak prices and do not account for time-dependent peak pricing.

When Gondola credentials are available, zot refreshes its public text-model
catalog in the background and adds the discovered models to `/model`.

Yolo-Auto is an OpenAI-compatible gateway with flat-rate plans, so no per-token
prices are shown. The default model, `qwen3.8-flash`, is available on free and
paid plans. The optional `yolo` route requires a paid plan. These models and
`yolo-small` ship with conservative client limits.

With `YOLO_AUTO_API_KEY` set or a key saved through `/login`, zot lists
`/v1/models` in the background on each catalog refresh, independently of the
six-hour public catalog cache. Discovered models use the key's plan-bounded
context windows and advertised reasoning levels, replacing the seed metadata.
The last discovered metadata is cached for startup resolution until the
background refresh completes. If discovery fails, zot falls back to the seed
models and conservative limits instead of retaining the previous key's live
metadata. Create a key at https://yolo-auto.com and see
https://yolo-auto.com/docs for the API reference.

## QwenCloud Token Plan

Select the Team or Individual entry for your region under `/login` → **API key**, or set the corresponding environment variable above and run zot with `--provider` and the provider ID. Plan-specific variables take precedence over the shared variable for that region.

International entries use the Singapore gateway. CN entries use the China gateway. The built-in text model catalog is filtered by plan and defaults to `qwen3.8-flash`. No `models.json` entry is needed.

Use a Token Plan key, not a pay-as-you-go `DASHSCOPE_API_KEY`. Login stores the key without probing. The first model request verifies access.

If you pass `--base-url`, explicitly select the Qwen provider you intend to use. Zot will not automatically select a Qwen Token Plan provider for an overridden endpoint.

## OpenRouter

OpenRouter is one of the API-key gateways in the table above. Its model list
comes from the six-hour public catalog and is optionally refreshed with your
key's presets. Every request zot sends to OpenRouter — chat, image generation,
model and preset discovery, and `/login` key validation — carries the
app-attribution headers OpenRouter documents at
https://openrouter.ai/docs/app-attribution:

| Header | Value |
| --- | --- |
| `HTTP-Referer` | `https://www.zot.sh` |
| `X-OpenRouter-Title` | `zot` |
| `X-Title` | `zot` |
| `X-OpenRouter-Categories` | `cli-agent` |

Requests are attributed when the provider is `openrouter` or when the request
targets `openrouter.ai` (including subdomains), so a custom or `models.json`
provider pointed at OpenRouter is attributed too. TrustedRouter receives only
`HTTP-Referer` and `X-Title`; other gateways never receive these headers.
Attribution is metadata only; it never affects whether a request succeeds.

- https://openrouter.ai/apps

Example:

```bash
export OPENROUTER_API_KEY=...
zot --provider openrouter
```

## Cheaper Inference

Use `CHEAPER_INFERENCE_API_KEY` or `/login` with provider `cheaperinference`.
The offline default is `gpt-5.4-mini`. At startup, authenticated discovery
adds the key's streaming Chat Completions models to `/model`, including
published context/output limits, reasoning, vision, and token prices. Media,
non-streaming, and Responses-only models are excluded from discovery.

Discovery refreshes even when the shared catalog cache is fresh. Failed
refreshes or logout remove previously discovered account entries, leaving the
offline default and explicit `models.json` overrides available. Command-backed
keys are not executed for background discovery.

Explicit and saved model IDs are preserved before discovery finishes, including
plain IDs such as `claude-fable-5`. Unknown IDs are validated by the gateway
rather than replaced with another model. Without catalog metadata, requests
use a conservative 4,096-token output limit. Use `models.json` to supply context
limits and capabilities when discovery is unavailable. Cached token prices are
estimates, not a quote for the route that ultimately serves a request.

## Opper

Use `OPPER_API_KEY` or `/login` with provider `opper`. Opper is an EU-hosted,
OpenAI-compatible gateway at `https://api.opper.ai/v3/compat`. The offline
default is `claude-sonnet-4-6`. At startup, authenticated discovery adds the
key's tool-capable chat models to `/model` from Opper's model list, including
published context/output limits, vision, reasoning, and token prices.
Embedding models and models without tool calling are excluded.

Bare names such as `claude-sonnet-4-6` are pools: Opper picks a provider per
request. A `provider/model` ID such as `anthropic/claude-sonnet-4-6` pins one
route. A pool reports the smallest limits of its members and the most
expensive member's prices, so cached prices are an upper bound, not a quote.

Discovery refreshes even when the shared catalog cache is fresh. Failed
refreshes or logout remove previously discovered entries, leaving the offline
default and explicit `models.json` overrides available. Explicit and saved
model IDs are preserved before discovery finishes and are validated by the
gateway. Without catalog metadata, requests use a conservative 4,096-token
output limit. Keys come from https://platform.opper.ai.

## Runcrate

Use `RUNCRATE_API_KEY` or `/login` with provider `runcrate`. Runcrate is an
OpenAI-compatible inference API at `https://api.runcrate.ai/v1`. Model IDs are
`vendor/model`, and the offline default is `deepseek-ai/DeepSeek-V4.1-Flash`.

Runcrate's model list is public. When a Runcrate key is configured, catalog
discovery adds its tool-capable chat models to `/model`, including published
context/output limits, vision, reasoning, and token prices. If the shared
catalog cache has no Runcrate models, discovery runs even while that cache
is fresh. Image, video, audio, and embedding models are excluded. The key
probe uses the same list, so a mistyped key is reported by the first request
rather than by `/login`.

Explicit and saved `vendor/model` IDs are preserved before discovery finishes
and are validated by the API. Without catalog metadata, requests use a
conservative 4,096-token output limit. Keys come from
https://www.runcrate.ai/dashboard/api-keys.

```bash
export RUNCRATE_API_KEY=...
zot --provider runcrate --model zai-org/GLM-5.3
```

## CloudGPU

Use `CLOUDGPU_API_KEY` or `/login` with provider `cloudgpu`. CloudGPU is an
OpenAI-compatible inference API at `https://cloudgpu.app/v1`. The offline
default is `deepseek-v4-flash`.

CloudGPU's model list is public. When a CloudGPU key is configured, catalog
discovery adds its chat models to `/model`. If the shared catalog cache has
no CloudGPU models, discovery runs even while that cache is fresh. The
`auto` alias and image, speech, and transcription models are excluded. The
list does not publish context, output, vision, or reasoning metadata, so
discovered models use a conservative 32,768-token context window, a
4,096-token output limit, and text input. The key probe uses the same list,
so a mistyped key is reported by the first request rather than by `/login`.

Explicit and saved model IDs are preserved before discovery finishes and are
validated by the API. Without catalog metadata, requests use a conservative
4,096-token output limit. Keys come from https://cloudgpu.app/api/console.

```bash
export CLOUDGPU_API_KEY=...
zot --provider cloudgpu --model glm-5.2
```

## MartLLM

Use `MARTLLM_API_KEY` or `/login` with provider `martllm`. MartLLM is an
OpenAI-compatible gateway at `https://api.martllm.com/v1` with models from
OpenAI, Anthropic, Google, DeepSeek, Qwen, GLM, Kimi and others. Model IDs are
`vendor/model`, and the offline default is `deepseek/deepseek-v4-flash`.

MartLLM was called UberLLM before, and the provider id `uberllm` still works as
an alias. `UBERLLM_API_KEY` is read when `MARTLLM_API_KEY` is unset, and keys
and saved configs stored under `uberllm` are used as `martllm`. Existing keys
work unchanged.

MartLLM's model list is public. When a MartLLM key is configured, catalog
discovery adds its tool-capable chat models to `/model`, including published
context/output limits, vision, reasoning, and token prices (including published
cache-read and cache-write rates). If the shared catalog cache has no MartLLM
models, discovery runs even while that cache is fresh. Models marked
unavailable are excluded. The key probe uses the same
list, so a mistyped key is reported by the first request rather than by
`/login`.

Explicit and saved `vendor/model` IDs are preserved before discovery finishes
and are validated by the API. Without catalog metadata, requests use a
conservative 4,096-token output limit. Keys come from
https://martllm.com/signup, and per-model prices are listed at
https://martllm.com/models.

```bash
export MARTLLM_API_KEY=...
zot --provider martllm --model anthropic/claude-sonnet-4.6
```

## Impact Relay

Use `IMPACT_RELAY_API_KEY` or `/login` with provider `impact-relay`. Impact
Relay is an OpenAI-compatible gateway at `https://api.impact-relay.com/v1`
with GPT, Claude, Gemini, Grok and other models, paid per token from one
balance. Model IDs are bare names such as `claude-sonnet-5-5`, and the offline
default is the zero-priced `qwen3.8-27b-free`.

Impact Relay's model list is public. When an Impact Relay key is configured,
catalog discovery adds its tool-capable chat models to `/model`, including
published context/output limits, vision, reasoning, and token prices
(including published cache-read and cache-write rates). If the shared catalog
cache has no Impact Relay models, discovery runs even while that cache is
fresh. The list rejects an invalid key, so `/login` reports a mistyped key.
When a model publishes its reasoning efforts, zot shows the supported levels
and maps unsupported requests to the nearest supported level.

Explicit and saved model IDs are preserved before discovery finishes and are
validated by the API. Without catalog metadata, requests use a conservative
4,096-token output limit. Keys come from https://impact-relay.com/api-keys,
and per-model prices are listed at https://impact-relay.com/models.

```bash
export IMPACT_RELAY_API_KEY=...
zot --provider impact-relay --model claude-sonnet-5-5
```

## Atlas Cloud

Use `ATLASCLOUD_API_KEY` or `/login` with provider `atlascloud`. Atlas Cloud is
an OpenAI-compatible gateway at `https://api.atlascloud.ai/v1` with models from
DeepSeek, Qwen, GLM, Kimi, Anthropic, Google, OpenAI and others. Model IDs are
`vendor/model`, and the offline default is `deepseek-ai/deepseek-v4-flash`.

Atlas Cloud's model list requires a key. When a key is configured, catalog
discovery adds its text-output chat models to `/model`, including published
context/output limits, vision, reasoning, and token prices (including cache-read
and cache-write rates). Image-generation entries are excluded. The catalog is
refreshed independently of the shared cache and kept in memory only. The key
probe uses the same list, so a mistyped key is reported by `/login`.

Explicit and saved `vendor/model` IDs are preserved before discovery finishes
and are validated by the API. Without catalog metadata, requests use a
conservative 4,096-token output limit. Keys come from
https://console.atlascloud.ai/api-keys.

```bash
export ATLASCLOUD_API_KEY=...
zot --provider atlascloud --model deepseek-ai/deepseek-v4-flash
```

## Atlara

Use `ATLARA_API_KEY` or `/login` with provider `atlara`. Atlara is a
local-first, OpenAI-compatible API at `https://api.atlara.ai/v1`: the Atlara
desktop app runs open models on your own computer, and the same key serves open
models (DeepSeek, GLM, Qwen) and Claude, GPT and Gemini in the cloud. Model IDs
are case-sensitive and either bare (`DeepSeek-V4.1-Flash`, `GLM-5.3`) or
`vendor/model` (`qwen/qwen3.8-27b`); the offline default is
`DeepSeek-V4.1-Flash`.

Atlara's model list requires a key. When a key is configured, catalog discovery
adds its chat models to `/model`; embedding, image-generation and transcription
models are excluded. The public model catalogue supplies context windows,
capabilities, and prices when available. With a known context window, output is
capped at 8,192 tokens or the context window, whichever is smaller. Without a
known window, the defaults are 32,768 tokens of context and 4,096 tokens of
output. The account list is kept in memory only and cleared on `/logout` or
successful key replacement. The key probe uses the same list, so a mistyped key
is reported by `/login`.

Explicit and saved model IDs are preserved before discovery finishes and are
validated by the API. Keys come from https://cloud.atlara.ai; docs are at
https://cloud.atlara.ai/docs.

```bash
export ATLARA_API_KEY=...
zot --provider atlara --model GLM-5.3
```

## TrustedRouter

Use `TRUSTEDROUTER_API_KEY` or `/login` with provider `trustedrouter`.
TrustedRouter is an OpenAI-compatible gateway at
`https://api.trustedrouter.com/v1` with models from OpenAI, Anthropic, Google,
DeepSeek, Qwen, GLM, Kimi and others. Model IDs are `vendor/model`, and the
offline default is `deepseek/deepseek-v4-flash`.

TrustedRouter's model list is public. When a TrustedRouter key is configured,
catalog discovery adds its tool-capable chat models to `/model`, including
published context/output limits, vision, reasoning, and token prices (including
published cache-read rates). If the shared catalog cache has no TrustedRouter
models, discovery runs even while that cache is fresh. Image, video, audio, and
embedding models are excluded. The key probe uses the same list, so a mistyped
key is reported by the first request rather than by `/login`.

Explicit and saved `vendor/model` IDs are preserved before discovery finishes
and are validated by the API. Without catalog metadata, requests use a
conservative 4,096-token output limit. Keys come from
https://trustedrouter.com/console/api-keys?utm_source=zot; docs are at
https://trustedrouter.com/docs?utm_source=zot. Requests to TrustedRouter send
`X-Title: zot` and `HTTP-Referer: https://www.zot.sh`.

```bash
export TRUSTEDROUTER_API_KEY=...
zot --provider trustedrouter --model z-ai/glm-5.3
```

## Local LM Studio server

Register the `lmstudio` provider through `/login`, choose `api key`, and select
`LM Studio`. Enter the server URL, for example `http://localhost:1234`, followed
by an optional API key. Zot validates the URL and stores the connection in
`$ZOT_HOME/auth.json`. Saving it does not require the server to be online.

A registered server URL is required for discovery. Zot does not probe localhost,
and an API key alone does not enable discovery. Unlike llama.cpp's
`LLAMA_BASE_URL`, `LMSTUDIO_BASE_URL` is not a registration mechanism. Your
current provider and selected model do not change when registering a server.

Open `/model` to refresh and select a discovered model. Zot also refreshes after
saving the connection, in the background on startup, and when selecting or
resuming an LM Studio model. After registration, you can select a model directly:

```sh
zot --provider lmstudio --model my-local-model
```

Discovery prefers `/api/v1/models` and falls back to `/v1/models` when the native
endpoint returns 404, 405, or 501. Authentication errors do not trigger fallback.
The native list excludes entries explicitly marked as embedding models. The
fallback only supplies IDs, so embedding filtering is best-effort.

Loaded models use their instance IDs and configured context lengths. Unloaded
models use their keys and advertised maximum context lengths. Quantization-specific
keys are preserved, but the separate native variant list is not expanded into
additional choices. Listing models does not load or download them. Inference
with an unloaded model depends on LM Studio's auto-loading settings. There is
no `/llama`-style management interface for LM Studio.

Missing context metadata defaults to 32,768 tokens. Output defaults to at most
4,096 tokens, or a quarter of the context window for smaller models. These are
estimates, not server guarantees. Discovered models have zero API pricing, and
token usage comes from inference responses. Reasoning controls are not enabled
automatically from capability metadata, which does not mean server-side reasoning
is disabled. Override metadata under `lmstudio` in `$ZOT_HOME/models.json`,
especially when an unloaded model will use a smaller context than advertised.
User entries take precedence over discovery.

The discovered catalog stays in memory, separate from the six-hour cloud model
cache and llama.cpp's entries. Failed refreshes retain the previous snapshot,
and `/model` reports discovery errors while keeping other providers accessible.
Use `/logout lmstudio` to remove the connection and stop discovery. The selected
provider and model remain saved, and zot can restart without the connection.
Reconnect through `/login` or select another provider through `/model` before
sending prompts. Background refresh never executes API-key commands.

The existing coding loop, tools, permissions, and built-in provider pricing
remain unchanged. For older builds without `LM Studio` in `/login`, the manual
OpenAI-compatible setup in [README.md](../README.md#local-models-with-ollama)
remains available.

## Local llama.cpp router

The `llama.cpp` provider connects to a multi-model router and is separate from the `ollama` provider. Ollama normally uses `http://localhost:11434`; entering that URL for llama.cpp management produces a 404 because Ollama does not implement the router endpoints.

Install a current llama.cpp build. On macOS:

```bash
brew install llama.cpp
# use `brew upgrade llama.cpp` for an existing installation
```

Start `llama-server` without `--model`, `-m`, or `-hf`. Those flags select one model and disable the router behavior zot expects.

```bash
mkdir -p ~/llama-models

llama-server \
  --models-dir ~/llama-models \
  --no-models-autoload \
  --jinja \
  --host 127.0.0.1 \
  --port 8080 \
  -ngl 999 \
  -c 32768
```

This configuration discovers GGUF files below `~/llama-models`, leaves model loading under explicit user control, enables chat templates, requests GPU offload, and sets a 32K context. Tune the GPU layers and context size for the available memory.

Check the management API before opening zot:

```bash
curl http://127.0.0.1:8080/health
curl http://127.0.0.1:8080/models
```

`/models` must return JSON with a `data` array. A 404 indicates the wrong URL, an older server build, or single-model mode.

To save the connection, run `/login`, choose `api key`, and select `llama.cpp`. Enter `http://127.0.0.1:8080`, without `/v1`, followed by an optional bearer key. zot validates the URL and stores both values in `$ZOT_HOME/auth.json`. Environment variables override the saved connection:

```bash
export LLAMA_BASE_URL=http://127.0.0.1:8080
export LLAMA_API_KEY=optional-secret
```

If a key is configured, start the router with the same `--api-key` value. A server bound only to `127.0.0.1` normally does not need authentication.

Use `/logout llama.cpp` to remove the saved connection. The selected provider and model remain saved, and zot can restart without the connection. Reconnect through `/login` or select another provider through `/model` before sending prompts. `LLAMA_BASE_URL` still overrides the saved connection. Non-interactive inference requires a configured server URL or an explicit `--base-url`.

After login, `/llama` becomes visible. It shows model state, searches Hugging Face for GGUF repositories, offers available quantizations, reports download and load progress, and explicitly loads or unloads models. Press `d` on a router-downloaded cache model to ask the router to remove it after confirmation. Models discovered through `--models-dir` or a preset are not removable through the router API and must be deleted from their configured source. Some llama.cpp versions retain shared Hugging Face repository artifacts such as `mmproj` files after removing the selected GGUF; remove that repository's cache directory manually if those artifacts are no longer needed. `HF_TOKEN` raises Hugging Face API limits and may be required for repository metadata. For gated files, approve access first and provide the authorized token to the `llama-server` process because the router performs the download.

Opening `/model` refreshes the router and displays its loaded models under provider `llama.cpp`. Unloaded models cannot handle inference and therefore remain exclusive to `/llama` until loaded. Inference is sent to the router's derived `/v1` endpoint.

Ollama downloads are stored in Ollama's internal layout and do not automatically become llama.cpp models. Obtain a GGUF copy through `/llama` or place GGUF files under `~/llama-models`, then restart the router after adding files manually.

## Cloud providers

### Amazon Bedrock

Bedrock is configured with AWS credentials, not a generic zot API-key entry.
Use one of these credential sources:

```bash
# AWS profile
export AWS_PROFILE=your-profile

# IAM access keys
export AWS_ACCESS_KEY_ID=AKIA...
export AWS_SECRET_ACCESS_KEY=...
export AWS_SESSION_TOKEN=... # only for temporary credentials

# Bedrock API key bearer token
export AWS_BEARER_TOKEN_BEDROCK=bedrock-api-key-...

# Region
export AWS_REGION=us-east-1
```

ECS task roles, IRSA, and other AWS SDK credential-chain sources are also
supported.

Example:

```bash
AWS_BEARER_TOKEN_BEDROCK=bedrock-api-key-... AWS_REGION=us-east-1 \
  zot --provider amazon-bedrock --model anthropic.claude-sonnet-4-5-20250929-v1:0
```

Some Bedrock models require regional inference-profile IDs for on-demand
throughput, such as `us.` or `eu.` prefixed model IDs. zot rewrites known
families automatically where possible. Claude Opus 5 uses
`global.anthropic.claude-opus-5`; zot maps the bare foundation-model ID to that
global profile and supports its adaptive reasoning levels. Amazon Ergo-1.0 is
available only through the `us.` and `global.` inference profiles (no in-region
invocation); zot maps the bare `amazon.ergo-1.0` ID to `global.amazon.ergo-1.0`.
Explicit profile IDs and ARNs are left unchanged.

zot reports an error if the Bedrock stream closes before `messageStop` or if
Bedrock reports `malformed_tool_use` or `malformed_model_output`. Tool calls
from these failed turns are not executed or saved to the conversation history.

### Google Vertex AI

Vertex can use a Google API key when available:

```bash
export GOOGLE_CLOUD_API_KEY=...
zot --provider google-vertex
```

For service-account or application-default credentials, set the standard
Google environment variables used by your deployment.

### Cloudflare AI Gateway

Cloudflare AI Gateway needs a Cloudflare token plus account and gateway IDs:

```bash
export CLOUDFLARE_API_KEY=...
export CLOUDFLARE_ACCOUNT_ID=...
export CLOUDFLARE_GATEWAY_ID=...
zot --provider cloudflare-ai-gateway
```

### Cloudflare Workers AI

Workers AI needs a Cloudflare token and account ID:

```bash
export CLOUDFLARE_API_KEY=...
export CLOUDFLARE_ACCOUNT_ID=...
zot --provider cloudflare-workers-ai
```

### Azure OpenAI Responses

```bash
export AZURE_OPENAI_API_KEY=...
export AZURE_OPENAI_BASE_URL=https://your-resource.openai.azure.com
export AZURE_OPENAI_API_VERSION=v1 # optional, v1 is the default
zot --provider azure-openai-responses
```

The provider uses Azure's Responses API. If deployment names differ from zot
model IDs, map them without changing the catalog:

```bash
export AZURE_OPENAI_DEPLOYMENT_NAME_MAP='gpt-5.6-luna=luna-preview,gpt-5.6-sol=sol-preview'
```

## Auth file

Credentials are stored in `$ZOT_HOME/auth.json` with user-only permissions
when zot creates the file.

Example:

```json
{
  "anthropic": { "api_key": "sk-ant-..." },
  "openai": { "api_key": "sk-..." },
  "google": { "api_key": "..." },
  "additional_api_key_creds": {
    "openrouter": { "api_key": "..." },
    "mistral": { "api_key": "..." }
  }
}
```

The top-level keys are used for providers with dedicated credential fields.
Other API-key providers are stored under `additional_api_key_creds`. Prefer
`/login` so zot writes the correct schema.

## Responses service tiers

In a local interactive session, `/fast` opens a picker for Off, Fast, and
Ultrafast with the current tier highlighted. Press Enter to apply the selection
or Esc to close the picker without changing tiers.
`/fast on` requests `service_tier: "priority"`, `/fast ultrafast` requests
`service_tier: "ultrafast"`, and `/fast off` leaves the field unset.
This applies to chat calls on OpenAI Responses, Codex, and custom
`openai-responses` routes. It does not change reasoning effort or apply to
compaction, non-interactive runs, or attached sessions. The selection is not
saved; starting a new session, resuming a session, or changing models resets it.

The status bar shows the requested tier, not what was served. Availability
depends on the provider, model, and account. The status bar's `base $…`
figure is a token-cost estimate at standard rates. It excludes any accelerated
tier surcharge, including for earlier requests after `/fast off`.

## Custom providers and models

Use `$ZOT_HOME/models.json` for private models, deployment aliases, local
servers, or OpenAI-compatible gateways that are not in the built-in catalog.
User entries override built-in entries with the same provider and model ID, and
adding a `models.json` no longer hides the built-in catalog: your entries are
merged on top of the baked-in and live-discovered models.

A top-level provider key that is not a built-in id defines a custom provider.
Give it a provider-level `baseUrl` and an `api` wire format (`openai` for
OpenAI-compatible Chat Completions, the default, `openai-responses` for the
OpenAI Responses API, or `anthropic` for the Anthropic Messages API). A
model-level `baseUrl` overrides the provider-level one for that model, and an
unknown `api` value falls back to `openai` with a warning.

```json
{
  "providers": {
    "my-company": {
      "baseUrl": "https://llm.mycompany.com/v1",
      "api": "openai",
      "models": [
        { "id": "company-llm-v2", "name": "Company LLM v2" }
      ]
    }
  }
}
```

### One gateway with multiple API formats

Define a separate custom provider for each wire format a gateway exposes.
The `api` setting belongs to the provider entry, not to an individual model;
zot does not choose a wire format from a model ID. For example, A2Agent
exposes Chat Completions, Responses, and Anthropic Messages at different
paths:

```json
{
  "providers": {
    "a2agent-chat": {
      "baseUrl": "https://a2agent.me/v1",
      "api": "openai",
      "models": [{ "id": "YOUR_CHAT_MODEL_ID" }]
    },
    "a2agent-responses": {
      "baseUrl": "https://a2agent.me/v1",
      "api": "openai-responses",
      "models": [{ "id": "YOUR_RESPONSES_MODEL_ID" }]
    },
    "a2agent-messages": {
      "baseUrl": "https://a2agent.me",
      "api": "anthropic",
      "models": [{ "id": "YOUR_MESSAGES_MODEL_ID" }]
    }
  }
}
```

Use model IDs available to your key and supported by the chosen API format.
The Anthropic entry uses the site root because zot appends `/v1/messages`;
the other entries use `/v1`. Set the corresponding
`A2AGENT_CHAT_API_KEY`, `A2AGENT_RESPONSES_API_KEY`, or
`A2AGENT_MESSAGES_API_KEY` environment variable to an A2Agent key before
selecting that entry. The same key can be used for multiple entries if its
group permits the models and formats. This example describes configuration;
it does not imply that every model supports every format or tool calling.

Custom providers are first-class: they appear in `--list-models`, `/model`, and
`/login`. `models.json` never stores secrets. If the endpoint requires a key,
supply it through `/login`, `--api-key`, or a derived environment variable in
upper snake case, so `my-company` reads `MY_COMPANY_API_KEY`. Because many
self-hosted gateways do not expose a model-list endpoint, custom provider keys
are accepted and stored without a verification probe; an invalid key surfaces
on the first model call. Custom providers with a configured base URL also work
without a key. If a stored, environment, or CLI key must be ignored for a
keyless endpoint, set `"auth": "none"` on that provider in `models.json`. This
also suppresses credentials during live model discovery. Use only with trusted
endpoints, since requests will be unauthenticated even if a key is available.

Provider-level and model-level `baseUrl` fields support `${VAR}` references,
for example `"baseUrl": "${ALIBABA_BASE_URL}"`. zot expands them from its own
process environment when loading `models.json`, including for discovery.
If a variable is unset or blank, zot warns and skips the provider (including
its models) or the individual model that contains the reference. Selecting
that provider or model returns an error rather than falling back to another
endpoint. Other configuration fields are not expanded.

To retrieve this custom provider's key from a password manager, add a matching
entry to `$ZOT_HOME/auth.json`:

```json
{
  "additional_api_key_creds": {
    "my-company": {
      "api_key_command": {
        "program": "op",
        "args": ["read", "op://Work/OpenAI/credential"],
        "timeout_ms": 120000
      }
    }
  }
}
```

The provider IDs in `models.json` and `auth.json` must match. Then select the
custom model directly:

```sh
zot --provider my-company --model company-llm-v2
```

### Live model discovery

A custom provider can list its models from the OpenAI-compatible `/models`
endpoint instead of, or in addition to, a static `models` array. Set
`"discover": true` at the provider level. Discovery is off by default so
existing configurations never gain network traffic, and it requires a
provider-level `baseUrl`. A `discover` flag without one is ignored with a
warning.

```json
{
  "providers": {
    "m4": {
      "baseUrl": "http://127.0.0.1:48000/v1",
      "discover": true
    },
    "m5": {
      "baseUrl": "http://127.0.0.1:48001/v1",
      "discover": true,
      "models": [
        { "id": "big-model", "contextWindow": 200000, "maxTokens": 16000 }
      ]
    }
  }
}
```

zot requests `<baseUrl>/models`, or `<baseUrl>/v1/models` when the base URL
has no trailing version segment, with a 3 second timeout. It refreshes in the
background on startup, when `/model` opens, and when launching with a
discovered model that is not yet in the catalog. The API key from the
environment or `auth.json` is sent as a bearer token when present. A missing key
is not an error because local servers commonly accept unauthenticated requests.
Background refresh never executes an `api_key_command`; opening `/model` does.

Besides the model ID, zot reads a context length reported per model as
`max_model_len` (vLLM, oMLX), `context_length`, or `context_window`.
Without one, discovered models default to a 32,768 token context. Output is
limited to 4,096 tokens, or the context length if smaller. Discovered models
have zero pricing and no reasoning controls. IDs containing `embed` are
skipped. Entries in the provider's `models` array override discovered metadata
for the same ID, which is how to raise limits or enable reasoning for a
specific model.

The discovered list stays in memory, separate from the six-hour cloud model
cache. A failed refresh keeps the previous snapshot for that provider and
`/model` shows the error while other providers stay usable. A persisted
selection of a discovered model survives restarts even though the model is not
in `models.json`. The `/models` wire format is assumed to be OpenAI style
(`{"data": [{"id": ...}]}`) regardless of the provider's `api` setting.

`/model` also lists custom providers with a configured base URL and no key.
`--list-models` prints the catalog before the background refresh completes,
so discovered models may be missing there.

`--list-models-json` exports the catalog filtered by the same provider availability
check as `/model`. It prints a JSON array sorted by provider then model ID, with
`provider`, `id`, `name`, `reasoning`, `context_window`, `max_output`, and `source`
fields. An empty result is `[]`.

Before exporting, it waits for discovery from registered LM Studio and llama.cpp
servers and opted-in custom providers. Each of these three refresh stages has a
three-second timeout, including one shared timeout for all custom providers.
Failures are reported on stderr while stdout remains valid JSON with the
available catalog entries. Cloud model metadata comes from the built-in catalog
and disk cache, without waiting for cloud discovery. Credential commands are never
executed for this export, so discovery requiring `api_key_command` is skipped.
Models already in the catalog for those providers can still be listed.

## Credential resolution

For each request, zot checks credentials in this order:

1. Explicit CLI key, such as `--api-key`.
2. Provider-specific environment variables (including derived custom-provider
   variables such as `MY_COMPANY_API_KEY`).
3. `$ZOT_HOME/auth.json`, including custom provider keys saved by `/login`.

`models.json` itself never stores credentials; it only describes models and
their endpoints.

Bedrock then uses the AWS SDK credential chain for the actual request.
