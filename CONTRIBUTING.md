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

## Pull requests

- **Title:** `type(scope): subject`, e.g. `fix(ui): keep column widths after refresh`. Types: feat, fix, security, perf, refactor, test, docs, ci, build, release, chore. PRs are squash-merged and the title becomes the commit subject.
- **Sign-off (DCO):** every commit needs a `Signed-off-by:` line with the author's name and email, certifying the [Developer Certificate of Origin](https://developercertificate.org). Commit with `git commit -s`; fix existing commits with `git rebase --signoff origin/main` and force-push. The `dco` check enforces it (bot commits are exempt). Run it locally with `scripts/ci/dco.sh origin/main HEAD`.
- Keep a PR to one change. Add a `CHANGELOG.md` entry for anything a user would notice.
- New dependencies must use a licence on the allow-list in `scripts/third-party-notices.sh`; the Licences check enforces it.
- You own your contribution: do not add `Co-Authored-By`, "Generated with" or similar attribution trailers. Using AI tools is fine; you are responsible for the result.

## Checks on every PR

| Check | What it runs |
|---|---|
| CI | golangci-lint (stricter linters apply to new code), codespell, `go test -race`, envtest, web lint/tests/build, kind e2e, macOS build |
| Security | govulncheck, `npm audit` on shipped packages, CodeQL |
| PR Title | the title format above |
| Licences | dependency licence allow-list, when `go.mod` or `web/package-lock.json` change |
| Sonar | SonarQube Cloud quality gate and coverage |
| CodeRabbit | AI review; advisory, it never blocks a merge |

Dependabot opens weekly grouped updates for Go modules, npm packages and GitHub Actions. Actions are pinned to commit SHAs; keep new ones pinned the same way.

## Licence

By contributing you agree that your work is licensed under the Apache License 2.0, as stated in [LICENSE](LICENSE).
