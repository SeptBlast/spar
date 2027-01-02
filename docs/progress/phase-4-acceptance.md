# Phase 4 acceptance walkthrough (AI, spec §7)

This records a live run of the AI features against a real model, and what still needs a person in front of the packaged app. Record each result as ✅ pass, ❌ fail (link the fix or issue), or ⏭ not run, with the date and the build version.

## Run of 2 January 2027

- **Build:** `main` at `f44dfbf` (A0–A5 merged), run with `make dev` and driven through the dev server in a browser, so native dialogs appeared on the desktop and were answered by hand. The same commit was installed as `/Applications/Spar.app` (`0.2.0-dev.f44dfbf`).
- **Cluster:** a throwaway envtest control plane (real kube-apiserver and etcd) seeded with GPU nodes, workloads, a Pod in `BackOff` and its Warning event. Its nodes have no kubelet, so pod logs cannot be read. No real cluster was used.
- **Provider:** Ollama 0.40.26 on `127.0.0.1:11434`, model `qwen2.5:7b`, added with the **Ollama** preset (local).

| # | Check | Result | Notes |
|---|---|---|---|
| 1 | AI is off until a provider is added; adding one sends nothing | ✅ | Settings → AI listed only the presets. Saving the provider wrote `config.yaml` and an audit entry; Ollama received no request. |
| 2 | **Test** sends one small request and reports tool use | ✅ | "Connected; tool use works." `toolUse: true` saved; audit `test-ai-provider` ok. |
| 3 | Nothing connects by itself (ADR 0008) | ✅ | A fresh start and a page reload connected nothing. One `connect` entry early in the run, before any click, was not reproduced and is not explained. |
| 4 | Diagnose previews the exact request before the first send of a session, and Cancel or waiting sends nothing | ✅ | Preview showed the system prompt, `cluster-data` blocks, provider (local) and ~715 tokens. Ollama had no request until **Send**. |
| 5 | Diagnose answers with likely cause, evidence links, next steps and token counts; the audit has provider, model, feature and tokens but no content | ✅ | Deployment `inference/llm-serving`: answer card with a link to the Service, 875 in / 147 out, audit entry without text. |
| 6 | Diagnose on a Pod whose node is unreachable | ❌ → fixed | The log read waited on the API server's kubelet dial (30 s), as long as the whole evidence budget, so Diagnose failed with "context deadline exceeded". Fixed in this PR: each log read has its own deadline and the logs block says they are unavailable; the rest of the evidence is sent. |
| 7 | Explain from the YAML editor's context menu | ✅ | Right-click showed **Explain this field** and **Explain this document**. `spec.replicas` was explained below the editor, using the schema's default. No second preview, as `first` intends. |
| 8 | Ask runs read-only tools, shows each call, and recovers from a failed call | ✅ | The model's first `list_resources` used an invalid field selector; the tool error went back as a `cluster-data` result and the model retried correctly. A follow-up in the same thread called `get_events` and found the BackOff. |
| 9 | ⌘K "Ask" finds the Ask command | ❌ → fixed | "Ask…" was 40th of 42 results and Enter opened a resource list: cmdk did not reorder groups by score. Fixed in this PR. |
| 10 | A `production` cluster has AI off by default, and Diagnose is refused with nothing sent | ✅ | Ticking Production set the AI setting to off; Diagnose showed "AI is off for this cluster", with no provider request and no audit entry. |
| 11 | Loosening a guard (un-ticking Production) asks in a native dialog | ✅ | Save waited on the native confirmation; after confirming, the audit recorded `production true->false, aiPolicy "off"->"any"`. |
| 12 | Settings are readable in the dark theme | ❌ → fixed | Native drop-downs (provider kind, default provider, preview, AI setting) were white with invisible text. Fixed in this PR. |
| 13 | A refused request shows a clean state | ❌ → fixed | The previous thread's token counter stayed under "AI is off for this cluster", and Retry was offered though it cannot succeed. Fixed in this PR. |

## Not covered by this run

- **Packaged app:** the CSP, the native window and the Keychain were not exercised from the signed build; a provider with an API key (Claude, OpenAI) was not tried.
- **Real clusters:** no EKS, GKE or AKS cluster; pod logs were unavailable throughout.
- **Suggested fixes:** the model did not propose a patch for the objects tried, so **Apply**, the diff and the conflict view from a fix were not exercised live (they are covered by `TestFix_*` and the `FixDiff` tests).

## Follow-ups

- Diagnose on a Deployment has no events or logs from its pods, so the model missed the Pod's BackOff; only diagnosing the Pod itself includes them.
- The Settings dialog always says `~/.spar/config.yaml`, even when `SPAR_HOME` points elsewhere.
- In `make dev` driven from a browser, Save waits silently while the native confirmation is open; in the packaged app the dialog is in front, so this only affects the dev setup.
- `make dev` with the Wails CLI the Makefile names (v2.17.0) rewrites `go.mod` to `wails/v2 v2.17.0`, but `go.mod` requires v2.17.4. Install the matching CLI (`go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.4`) and update the Makefile comment, or the downgrade ends up in a commit.
