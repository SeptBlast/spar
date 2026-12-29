# Notes for AI coding agents

Spar is a desktop Kubernetes IDE: a Go backend (`internal/`, `cmd/spar`, Wails v2) and a React/TypeScript UI (`web/`). It runs with the user's cluster credentials.

## Rules

- Never contact a cluster without an explicit user action (ADR 0008). Never weaken read-only or production guards or confirmation dialogs.
- Never log or persist tokens, client certificates, kubeconfig contents or Secret data.
- Don't edit generated code: `web/src/wailsjs/` (Wails bindings) and `web/dist/`.
- Follow existing ADRs in `docs/adr/`; propose a new ADR for architectural changes.
- No attribution trailers (`Co-Authored-By`, "Generated with") in commits or PR text.

## Checks before you finish

```sh
make lint            # golangci-lint; stricter linters apply to code new since origin/main
make test            # go test ./internal/...
make spell           # codespell
npm --prefix web run lint && npm --prefix web test   # when web/ changed
```

Kubernetes-layer changes: also `make test-envtest`. PR titles: `type(scope): subject` (see CONTRIBUTING.md).
