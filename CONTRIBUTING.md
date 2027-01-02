# Contributing to Spar

Thanks for helping. Spar runs with people's Kubernetes credentials, so changes are reviewed for safety first and features second.

## Before you start

- For anything bigger than a small fix, open an issue first so the approach can be agreed.
- Security problems go through the private process in [SECURITY.md](SECURITY.md), never a public issue.
- Read the ADRs in `docs/adr/`. In particular, Spar never contacts a cluster without an explicit user action (ADR 0008).

## Development

Setup and commands are in the README under **Development**. The usual loop:

```sh
make dev                  # desktop app with hot reload
make lint && make test    # Go
npm --prefix web run lint && npm --prefix web test   # UI
make spell                # typos (codespell)
```

Integration and end-to-end tests (`make test-envtest`, `make test-e2e`, Playwright) run in CI; run them locally when you touch the Kubernetes layer or the UI flows they cover.

Other useful commands: `make perf` (10k-pod benchmark), `make web` (frontend only), `make lint-all` (every linter on all code), `make release-dry` (unsigned release DMG).

### End-to-end tests

```sh
kind create cluster --config test/e2e/kind.yaml   # cluster "spar-e2e", context kind-spar-e2e
make test-e2e
(cd web && npx playwright install chromium && npx playwright test)
kind delete cluster --name spar-e2e
```

`kind create cluster` switches your kubectl current context to `kind-spar-e2e`; switch back with `kubectl config use-context <yours>`. The Playwright run uses a temporary `SPAR_HOME` whose only kubeconfig source is the kind cluster, so it never sees your other clusters or `~/.spar`.

### Live measurements (read-only)

`test/live` measures cold sync against a real cluster. It is behind the `live` build tag and skips unless `SPAR_LIVE_CONTEXT` names a kubeconfig context:

```sh
SPAR_LIVE_CONTEXT=my-context go test -tags live -count=1 -v -run ColdSync ./test/live/
```

It issues only GET, LIST and WATCH requests, plus the SelfSubjectAccessReviews that Spar's normal subscribe path creates.

## Pull requests

- **Title:** `type(scope): subject`, e.g. `fix(ui): keep column widths after refresh`. Types: feat, fix, security, perf, refactor, test, docs, ci, build, release, chore. PRs are squash-merged and the title becomes the commit subject.
- **Sign-off (DCO):** every commit needs a `Signed-off-by:` line with the author's name and email, certifying the [Developer Certificate of Origin](https://developercertificate.org). Commit with `git commit -s`; fix existing commits with `git rebase --signoff origin/main` and force-push. The `dco` check enforces it (bot commits are exempt). Run it locally with `scripts/ci/dco.sh origin/main HEAD`.
- Keep a PR to one change. Add a `CHANGELOG.md` entry for anything a user would notice.
- New dependencies must use a licence on the allow-list in `scripts/third-party-notices.sh`; the Licences check enforces it.
- You own your contribution: do not add `Co-Authored-By`, "Generated with" or similar attribution trailers. Using AI tools is fine; you are responsible for the result.

## Continuous integration

One workflow, `.github/workflows/ci.yml`, runs in three stages. A pull request that changes only documentation runs the title and sign-off checks and skips the rest.

1. **Checks**, in parallel:
   - **title:** the pull-request title format (pull requests only);
   - **dco:** sign-off on every commit;
   - **go:** golangci-lint (the stricter linters report only code new since `origin/main`), codespell, `go test -race ./internal/...` with coverage, and `make test-envtest`;
   - **web:** `npm ci`, lint, tests with coverage, and the production build;
   - **govulncheck**, **npm-audit** (shipped dependencies), **licences** (the dependency licence allow-list) and **codeql**.
2. **Integrate**, after go and web: **e2e** (kind, the Go e2e tests and the Playwright smoke test), **build** (`wails build` on macOS) and **sonar** (the SonarQube Cloud quality gate, at least 80 % coverage on new code).
3. **Release**, for a `vX.Y.Z` tag only; see [Releasing](#releasing).

| Event | Runs |
|---|---|
| Pull request | stages 1 and 2 |
| Push to `main` | stages 1 and 2, without the title check |
| Tag `vX.Y.Z` | the checks, e2e, then the release; a failing check stops the release |
| Weekly (Mondays) | govulncheck, npm-audit and codeql |
| Manual run | stages 1 and 2; with `release_version` set, also an unsigned release DMG |

Editing a pull-request title does not re-run the pipeline; re-run the title job after fixing a title. CodeRabbit reviews pull requests but never blocks a merge. Dependabot opens weekly grouped updates for Go modules, npm packages and GitHub Actions. Actions are pinned to commit SHAs; keep new ones pinned the same way.

## Releasing

A tag `vX.Y.Z` on `main` runs the release stage on a macOS runner once the checks pass:

1. `scripts/release/macos.sh` builds the universal app with the version linked in, bundles `LICENSE`, `NOTICE` and `THIRD_PARTY_NOTICES.txt`, signs it with the Developer ID and the hardened runtime, then notarizes and staples the app and the DMG.
2. The workflow publishes a GitHub Release with the DMG, `SHA256SUMS` and its Sigstore signature, an SPDX SBOM and the third-party notices. Tags with a suffix (`v0.2.0-rc.1`) become pre-releases.
3. For final releases it renders `packaging/homebrew/spar.rb.tmpl` and pushes `Casks/spar.rb` to the `homebrew-tap` repository of the same owner.

One-time setup: `scripts/release/setup-secrets.sh` walks through the Developer ID certificate, the App Store Connect API key for notarization and the tap deploy key, and stores them as GitHub secrets. Add user-visible changes to `CHANGELOG.md` before tagging.

## Licence

By contributing you agree that your work is licensed under the Apache License 2.0, as stated in [LICENSE](LICENSE).
