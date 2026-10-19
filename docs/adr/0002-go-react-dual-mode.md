# 0002: Go + React, one codebase for desktop and server

- **Status:** Accepted, 2026-10-19

## Context
We want a Lens-style desktop app now and a shared team deployment later, without a rewrite. Options: Tauri (Rust + React, desktop only), a self-hosted Go web app only, or a Go core with two entry points.

## Decision
A Go backend exposing one `core.API` interface, with two thin adapters:
- `cmd/spar`: a Wails desktop app (bindings + events, no TCP listener);
- `cmd/spar-server`: JSON-RPC over WebSocket.

A single React + TypeScript UI chooses its transport at startup.

## Consequences
- `client-go`, the Helm SDK and the `kubectl` libraries are native Go, so we reach Lens's features with less code.
- Every feature is written once. The transport is the only part that differs between modes.
- `core.API` must stay transport-agnostic: no Wails or HTTP types in `internal/core`.
