# AGENTS.md

Agent guidance for `agentre-server`.

## What this is

Agentre Server — SaaS backend. Accounts + RFC 8628 Device Flow.

Go 1.26 on the [cago](https://github.com/cago-frame/cago) framework, MySQL 9.7 + Redis 7,
with a React 19 + Vite + Tailwind + shadcn frontend embedded into the binary via `//go:embed`.
Module path is `github.com/agentre-hub/agentre-server`. It is a standalone backend
module and is not imported by the sibling repositories.

Part of a multi-repository checkout: it is developed alongside the sibling desktop app and the
community hub, and each repository commits independently. The sibling desktop app's Go
module is **not** a backend dependency: server Go code must never import it. The frontend does
consume the host-neutral `@agentre-hub/agentre-ui` and `@agentre-hub/agentre-wire` packages
owned there, pinned to immutable Git commits; those packages must never import either host.
Cross-repository facts live in [`../AGENTS.md`](../AGENTS.md).

## Read this before you touch anything

| When you are… | Read | What it owns |
| --- | --- | --- |
| Running anything, or adding a command | [docs/develop.md](docs/develop.md) | Commands, layout, the enforced rules and their exemptions, commit flow, migrations |
| Adding an endpoint / service / repository | [docs/architecture.md](docs/architecture.md) | Layering, dependency direction, "how to add an X" |
| Adding a scheduled task, or assuming only one replica is running | [docs/architecture.md](docs/architecture.md) | What you may assume about process-local state, how to add a cron job |
| Writing any test | [docs/testing.md](docs/testing.md) | What to write per layer, sqlmock vs mockgen, build tags, the guard tests |
| Confirming a change actually works | [docs/verification.md](docs/verification.md) | Which form a one-off check takes — drive it by hand before writing a spec — scratch workflow, verdicts and report rules |
| Touching the frontend | [docs/architecture.md](docs/architecture.md) + [docs/design.md](docs/design.md) | Shared-package ownership and consumption; colour tokens, dark/light, responsive, i18n, async state, accessibility, the new-page recipe |
| Deploying, or changing the image/chart/workflow | [deploy/README.md](deploy/README.md) | Docker and Kubernetes deployment, chart values, etcd seeding, the Gitea pipeline |
| Adding a log line, metric or span | [docs/observability.md](docs/observability.md) | Log levels and fields, metrics, traces |
| Editing docs | [docs/documentation.md](docs/documentation.md) | Who owns which fact, how docs are fact-checked |

## Non-negotiables

These are enforced mechanically. When a task conflicts with one, **stop and ask** — do not work around it.

1. **TDD: red → green → refactor.** No production code without a failing test first;
   [docs/testing.md](docs/testing.md#the-cycle) owns the complete workflow.

2. **This repo has zero build tags. Do not add one.** Test-only assets use package
   isolation instead; [docs/testing.md](docs/testing.md#build-tags) owns the rationale
   and guard.

3. **One concept, one implementation.** Colours come from tokens, never literals
   (`no-restricted-syntax`). UI copy comes from `t()`, never literals (`i18next/no-literal-string`).
   Logs go through `logger.Ctx(ctx)`, never `fmt.Print`/`log.Print` (`forbidigo`).
   Adding an exemption means writing the reason next to it.

   For frontend concepts also rendered by the desktop, the one implementation lives in
   `../agentre/frontend/packages/agentre-ui`; server keeps only its host adapter, routing
   and transport. Do not add or preserve a functionally equivalent local component. Move
   shared code in dependency order — shared-package test and implementation, desktop
   verification and push, pinned revision update here, then local duplicate removal — as
   specified in [docs/architecture.md](docs/architecture.md#shared-frontend-packages).

4. **Dependencies flow one way**: `api/controller → service → repository → model/entity`.
   `internal/pkg/*` is cross-cutting and must never import service or repository.
   Service uses repository **interfaces** for data operations (mockgen) and may orchestrate
   their shared transaction through `db.Ctx` / `db.WithContextDB`.

5. **Do not modify a migration that has shipped.** Append a new patch migration to the
   end of `migrationList()`; prefer native SQL for DDL. The four first-release baselines
   (`202612010101`–`202612010104`: account, device, sync, session) may still be edited
   until the first release is deployed — the first version has one schema, so new tables
   and columns go into them. From the first deployed release on they are frozen like any
   other migration and every change is an appended patch. Their plain `CREATE TABLE`
   statements (no `IF NOT EXISTS`, `users` created first) are what makes a pre-baseline
   database fail on the first statement without being changed.

6. **Do not touch files unrelated to your task.** No drive-by renames, reformatting, or
   dead-code cleanup — it buries the real change and breaks `git bisect`. Flag what you
   noticed instead of fixing it on the side.

## Architecture at a glance

```
cmd/server/main.go          component registration and startup order
internal/
  api/                      request/response structs + router.go (route tree, middleware groups)
  controller/*_ctr/         thin: validate → call service → return
  service/*_svc/            business logic; interface + singleton + private impl
  repository/*_repo/        data access; interface + Register/accessor + db.Ctx(ctx)
  model/entity/*_entity/    rich entities — Check(ctx) / IsActive() live here, not in service
  middleware/               session auth, device JWT, CSRF, rate limit, RFC 8628 error fields
  pkg/                      cross-cutting: jwt, session, usercode, wireversion, code (i18n errors)
  task/crontab/             scheduled cleanup
  web/                      embed.FS SPA mount, /v1 passthrough
migrations/                 gormigrate; four frozen first-release baselines, then append-only
frontend/                   React 19 + Vite + Tailwind + shadcn
e2e/                        real server/MySQL/Redis smoke + `serve`/`drive` + gitignored scratch
```

The auth shape for every route is visible in `internal/api/router.go`; the common forms are
public, browser session (+ CSRF), device JWT, and `SessionOrDeviceAuth` for either.

## Conventions

- Commits: **gitmoji** (`✨ scope: summary`). Comments and commit messages in Chinese; docs in English.
- Linters: golangci-lint v2 (Go), ESLint flat config (frontend). Both run in `make lint` and in CI.
- Mocks: `//go:generate mockgen`, regenerate with `make mock`.
- Config never lands on disk from code: tracked files are templates, runtime copies
  are gitignored, and secrets come from env via `bootstrap.LoadServerConfig`.
- `make e2e` is the sole automated E2E route; [`e2e/README.md`](e2e/README.md)
  owns real dependencies, CI, isolation, cleanup, and `serve + drive + scratch`.

## Related specs

- Foundation design: [`../agentre-hub/docs/superpowers/specs/2026-06-16-hub-foundation-design.md`](../agentre-hub/docs/superpowers/specs/2026-06-16-hub-foundation-design.md)
