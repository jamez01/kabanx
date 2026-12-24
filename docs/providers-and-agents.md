# Providers & Agents

kabanx supports multiple AI coding CLIs behind a unified provider layer (`internal/provider`).

## Supported Providers

| ID | Name | Binary | Headless Mode | Interactive Mode | Effort Levels | MCP Flag |
| --- | --- | --- | --- | --- | --- | --- |
| `claude` | Claude Code | `claude` | `-p <prompt> --output-format json --permission-mode dontAsk` | `--model`, `--effort`, `--allowedTools`, `--mcp-config`, `-- <prompt>` | `low`, `medium`, `high`, `xhigh`, `max` | Yes (`--mcp-config`) |
| `opencode` | OpenCode | `opencode` | `run --standalone --auto --format json <prompt>` | `--standalone --auto --prompt <prompt>` | — | No (global file) |
| `agy` | Antigravity | `agy` | `-p <prompt> --mode auto --output-format json` | `--mode auto --model ... --effort ... -i <prompt>` | `none`, `low`, `medium`, `high`, `xhigh`, `max` | No (CLI reg) |
| `codex` | Codex CLI | `codex` | `exec --full-auto <prompt>` | `--model ... -c model_reasoning_effort=... -- <prompt>` | `low`, `medium`, `high` | No (global TOML block) |
| `gemini` | Gemini CLI | `gemini` | `-p <prompt> --yolo` | `-m ... -i <prompt>` | — | No (global `settings.json`) |

## Binary Discovery

Each provider binary is resolved via `PATH` first, then common user-local installation locations (helpful when launching kabanx from a desktop menu with a minimal `PATH`):

- **Linux / macOS:** `~/.local/bin`, `~/.<bin>/bin`, `~/.npm-global/bin`, `~/.local/share/mise/shims`, `~/.nvm/current/bin`, `/opt/homebrew/bin`, `/usr/local/bin`, `/usr/bin`
- **Windows:** `%LOCALAPPDATA%\Programs\<bin>\<bin>.exe`, `%APPDATA%\npm\<bin>.cmd`/`.exe`, `%USERPROFILE%\.local\bin\<bin>.exe`, `%USERPROFILE%\.<bin>\bin\<bin>.exe`

## Enable/Disable Policy & Resolution Order

Provider resolution respects disabled providers and per-card overrides:

1. **Explicit per-card override (`agent_provider`)** — If set on a task, that provider *must* be installed and enabled (otherwise an error is returned).
2. **Role / default provider (`worker_provider`)** — Used if installed and enabled.
3. **Claude Code fallback (`claude`)** — Used if installed and enabled.
4. **First installed enabled provider** — Used if none of the above match.

The currently selected default `worker_provider` cannot be placed in `disabled_providers`.

## Per-Card Overrides

Each task card can specify:

- **`agent_provider`** — Force a specific AI provider CLI for this card.
- **`agent_effort`** — Override reasoning effort for providers that support it (normalized via `NormalizeEffort`; unsupported values are ignored).

## Model Listing

- **`agy` & `opencode`:** kabanx queries `<binary> models` directly (10-second timeout) and parses the output.
- **`claude`:** Curated aliases (`sonnet`, `opus`, `haiku`, `claude-sonnet-4-5`, `claude-opus-4-5`).
- **`gemini`:** Curated list (`gemini-2.5-pro`, `gemini-2.5-flash`).
- **`codex`:** Curated list (`o3`, `o4-mini`, `gpt-4.1`).

## Permission Denial Extraction

After a headless run, kabanx parses both structured `permission_denials` JSON payloads (e.g., from Claude Code) and fallback denial phrases in stdout/stderr. For denied `Bash` commands, kabanx suggests a scoped tool pattern (such as `Bash(gh pr view *)`) so you can approve it in one click and resume the task.
