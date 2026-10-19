# 0004: Pluggable AI providers, read-only tools, redaction by default

- **Status:** Accepted, 2026-10-19

## Context
AI diagnosis is the main paid Lens feature we're replacing. Some clusters hold customer workloads whose data must not leave our infrastructure.

## Decision
- One `Provider` interface, two implementations: `anthropic` (Claude) and `openaicompat` (OpenAI, Simplismart, vLLM, LiteLLM, with **Ollama as a preset**).
- AI is off until configured. API keys live in the OS keychain or in server Secrets.
- The model gets **only read-only tools**. Proposed fixes are shown as diffs and applied through the normal guarded, audited write path.
- Secrets are never sent. Regex redaction runs on logs, env vars and annotations before any request.
- Per-cluster `aiPolicy`: `off | local-only | any`. An optional preview shows what will be sent.

## Consequences
- No dependency on one vendor; sensitive clusters can be pinned to self-hosted models.
- Redaction is a security boundary and needs golden-fixture tests.
