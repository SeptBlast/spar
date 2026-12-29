## What and why

<!-- What changes, and the problem it solves. Link the issue: Fixes #123 -->

## How it was tested

<!-- Commands you ran (make test, make test-envtest, npm --prefix web test, Playwright) and what you checked by hand. -->

## Checklist

- [ ] Title follows `type(scope): subject` (feat, fix, security, perf, refactor, test, docs, ci, build, release, chore)
- [ ] `make lint` and `make test` pass; `npm --prefix web run lint` and `npm --prefix web test` pass if `web/` changed
- [ ] No new cluster contact without an explicit user action (ADR 0008), and read-only/production guards still apply
- [ ] User-visible change noted in `CHANGELOG.md`
- [ ] Docs or ADR updated if behaviour or architecture changed
