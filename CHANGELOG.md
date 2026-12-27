# Changelog

All notable user-visible changes. Versions follow [Semantic Versioning](https://semver.org/); release notes on GitHub list every merged pull request.

## Unreleased

### Added
- Apache License 2.0, `NOTICE`, `SECURITY.md`, and third-party licence notices bundled in the app.
- Signed and notarized macOS releases (universal DMG) and a Homebrew cask.
- The version is shown in About Spar and the Debug panel, and recorded in each audit entry.

### Security
- Phase 0 hardening: cluster guard tags bound to their kubeconfig file and context; reloads tear down stale connections; native confirmation for clearing guards, adding kubeconfig sources, adding credential plugins and production scale-to-zero; complete, sanitized and rotated audit log; output and session limits; call timeouts; tighter CSP and webview hardening; dependency updates (`golang.org/x/net` v0.64.0, `monaco-editor` 0.58, `dompurify` 3.5).

### Changed
- Requires macOS 13 (Ventura) or later.
