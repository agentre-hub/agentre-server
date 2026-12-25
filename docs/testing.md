# Testing

## The cycle

Red → green → refactor. No production code without a failing test first. For a bug:
write the regression test, **run it and watch it fail for the right reason**, then fix.
A test that was never seen red proves nothing — it may be asserting something that was
already true.

If you cannot reproduce a reported bug, say so explicitly rather than changing code
speculatively. And do not add a guard in the consumer to paper over a producer bug.

## What to write, per layer

| Layer | Tool | Rule |
| --- | --- | --- |
| Entity | plain table tests | Business rules (`Check`, `IsActive`, state transitions) live here, so test them here |
| Repository | **sqlmock** | **Never start a real MySQL.** `internal/testutils.Database(t)` gives you a mysql-dialect sqlmock through ctx |
| Service | **mockgen**, plus sqlmock for transaction owners | Inject repo mocks via `xxx_repo.RegisterXxx(mock)`; a service may use `db.Ctx(...).Transaction` to orchestrate repository calls |
| Controller | `muxtest.TestMux` | Build the route tree, `testMux.Do(ctx, req, resp)` |
| Migrations | sqlmock for the runner; real MySQL for DDL | Do not duplicate schema text in unit tests — see below |
| Browser | `e2e/` | See [verification.md](verification.md) |

Repository tests are the rule people break first. sqlmock keeps them fast and hermetic;
a real database makes them order-dependent and slow, and they start failing for reasons
that have nothing to do with the code.

**Write expectations in the dialect the driver actually speaks** — backtick-quoted
identifiers and `?` placeholders. `testutils.Database` deliberately has no dialect
translation layer: rewriting the emitted SQL into some other dialect before matching means
the test pins a string the database will never receive, and the next reader concludes the
service talks to a different engine than it does. If an expectation looks wrong against
MySQL, the expectation is wrong.

**Plugin sources.** The server refuses every address that is not public, so a test never
points it at `127.0.0.1` and production has no switch for it. Pass `LookupIP`, `Dial`,
`RootCAs` and `SSLCAInfo` in `plugin_ui_svc.Config` instead: the name resolves to a public
address, the connection goes to a local TLS server, and every production check still runs.
`plugin_ui_svc/hub_test.go` does this for service tests and `e2e/pluginreplica` for the
browser journey.

There is no cross-layer tier. A test that stands up its own `gin.New()` and hand-writes
the `code`/`msg`/`data` envelope is not testing the wiring — it is testing a second
implementation of it, one that stays green while the real `internal/api/router.go` breaks.
Test each layer at its own seam, use `muxtest.TestMux` when you need the real route tree, and leave genuine
end-to-end wiring to `make e2e`, which runs the formal server against real MySQL
and Redis without API route mocks. Repository unit tests still use sqlmock and
service unit tests still use mockgen; see [`../e2e/README.md`](../e2e/README.md).

## Assert behaviour, not implementation text

Do not write unit tests that read source, generated SQL, configuration text or another
implementation artifact and then use `Contains`, regular expressions or snapshots to
repeat facts already written there. In particular, do not duplicate migration table names,
columns, types, defaults, indexes, collations or migration IDs in a test. Those assertions
do not exercise MySQL or user-visible behaviour; they only create a second copy of the
implementation that must be edited in lockstep with the first. (The first-release baseline
IDs and its "`users` first, no `IF NOT EXISTS`" shape are asserted once in
`migrations/migrations_test.go`: that is the one-off merge invariant, and nothing else can
observe it without a database.)

Two guards read source on purpose. `internal/model/entity/schema_test.go` parses the
baseline DDL out of `migrations/*.go` and compares it with the entity structs. It restates
no column of its own — both sides are the implementation, and what it asserts is that they
agree (every writable field has a column, every table is claimed by an entity). That drift
would otherwise surface only as a SQL error at runtime.
`internal/repository/sync_repo/guard_test.go` reads the package (and the rest of
`internal/`) to assert that statements against `sync_objects` / `sync_avatars` still take
their gorm session from `internal/pkg/sqllog`, so their log lines keep the sync fields: a
copied `db.Ctx(ctx).Create(&row)` would lose the table/account/object context, and no
behavioural test can see the statement path somebody *did not* write. The global
placeholder/error protection itself is pinned by `internal/pkg/sqllog`'s sqlmock tests and
`cmd/server/startup_order_test.go`; both guards would otherwise be caught only in production.

This rule is about the **subject under test**, not a blanket ban on comparing strings.
Exact string assertions remain appropriate when the string is itself an observable contract,
such as an API error code, serialized wire value, localization result, generated command or
log field required by a specification. Sqlmock may likewise match SQL emitted by repository
code when that is the package's database interaction seam. What is not useful is inspecting
the migration or source text itself and asserting that it contains another copy of the same
schema or implementation choice.

Test the owner at a real seam instead: pure business rules with inputs and outputs,
repositories through their emitted database operations, controllers through the mux, and
migration DDL by starting the server against real MySQL and reading the resulting schema
back. Tests for migration orchestration may use sqlmock to cover locking, ordering, error
propagation and cleanup because those are executable control-flow behaviours independent of
the DDL text.

## Build tags

**Do not put a build tag on a test file.** `_test.go` is already excluded from `go build`,
so a tag protects nothing from shipping. What it does do is make `go test ./...` skip the
file — and print `[no test files]`, which reads exactly like "this package has no tests".
The suite stays green while the tests do not run, and nothing distinguishes a tagged-out
package from one that was never tested.

If you have a test-only asset that genuinely must not ship (a bearer resolver that accepts
any self-issued token, say), put it in its own package and import it **only from
`_test.go` files**. The Go linker then keeps it out of the binary, because nothing
reachable from `main` references it. Assert that rather than trusting it:

```go
// internal/middleware/bearertest/isolation_test.go
out, err := exec.Command("go", "list", "-deps", target).Output()
// ...fail if the bearertest package appears in the dependency graph
```

That is strictly stronger than a build tag: it also catches production code importing
the package, which is the path by which a self-issued token would actually leak.

### There are zero build tags

`git grep '//go:build'` returns nothing, and it should stay that way. Anything that seems
to need a tag is either (a) a test-only asset, which the package-isolation trick above
handles, or (b) a test needing external infrastructure — which gets its **own entry point**
(`make e2e`, or a hand-driven run per [verification.md](verification.md)), never a tag.
A target you did not run is obvious; a tagged-out test is invisible.

## Migration compatibility is not automated

There is no focused migration test against representative existing rows. `make e2e`
executes startup migrations on a real dedicated E2E database, but that baseline is not
upgrade-compatibility coverage.

Per [Assert behaviour, not implementation text](#assert-behaviour-not-implementation-text),
no unit test duplicates schema details as string assertions; the one test that parses
migration DDL, `internal/model/entity/schema_test.go`, only checks that entities and the
baseline agree. `migrations/migrations_test.go` covers the named-lock runner and the
first-release baseline's shape (four new IDs, no `IF NOT EXISTS`, `users` created by the
first statement) — the latter is the one-off merge invariant, not a copy of the schema.
Neither makes MySQL parse the DDL or exercise upgrades from representative historical
rows. A green baseline E2E database therefore does not prove upgrade safety.

So when you touch `migrations/`, verify it by hand before merging:

```bash
make dev                       # migrations run at startup against db.dsn; watch for errors
mysql --host <host> --user <user> --password <database> -e 'SHOW TABLES' # read tables back directly
```

Write that check up under `e2e/scratch/<scenario>/` per [verification.md](verification.md) —
for migrations the evidence is the table list, not a screenshot, and nothing needs authoring.

`migrations/migrations_test.go` covers the named-lock wrapper `withMigrationLock`: the
`GET_LOCK` retry, execution only after acquisition, `RELEASE_LOCK`, and `NULL` handling,
plus the baseline shape above. Those hermetic assertions still say nothing about whether
MySQL accepts a migration or whether it preserves existing production-shaped data.

## The jsdom environment

Frontend unit tests run under jsdom, which is missing things a browser has. Fill the gap
in **`frontend/src/test/setup.ts`** (wired as vitest's `setupFiles`) — never by mocking
the module that happens to touch it.

The distinction matters. Mocking the theme exports from `@agentre-hub/agentre-ui` in each test file that renders the shell
would make those files pass, but they would then be exercising a hand-written stand-in
instead of `ThemeProvider` + `useTheme` — the wiring the test is nominally about stops
being covered, in every file, silently. A shim in the setup file leaves the component
under test untouched.

Six shims live there today, all installed only when the runtime lacks them:

- **`localStorage` / `sessionStorage`.** Node ≥ 22 puts a built-in `localStorage` getter
  on `globalThis` that resolves to `undefined` without `--localstorage-file`, *and* it
  shadows jsdom's own implementation, so the shared `ThemeProvider` fails when it reads the stored choice.
- **`matchMedia`.** jsdom has never implemented it; `ThemeProvider` reads it for the
  system colour scheme.
- **`scrollIntoView`.** jsdom does not implement it; Radix Select uses it to bring the
  selected item into view when the menu opens.
- **`ResizeObserver`.** jsdom does not implement it; the transcript virtualizer uses it
  to measure the viewport and row heights.
- **`isSecureContext`.** jsdom does not define it. It is computed once from the origin at
  install time, so a test that replaces `window.location` with a literal does not turn the
  page insecure.
- **`Range.getClientRects` / `getBoundingClientRect`.** Without them ProseMirror throws in
  TipTap's `scrollToSelection` after every transaction — outside any awaited stack, so every
  test passes and the vitest run still exits non-zero.

Anything that needs real layout — a card overflowing a phone viewport, a flex row that
will not shrink — cannot be tested here at all. jsdom computes no layout. That belongs
in `e2e/`, under the `mobile-chromium` project.

## Guard tests

Some tests assert that a **convention is still enforced** rather than that code works.
They live next to what they guard.

| Guard | Asserts |
| --- | --- |
| `cmd/server/startup_order_test.go` | `main` installs SQL logging after the database opens and before the migrations, and runs the provider-key check after the migrations and before the scheduled tasks and the HTTP server |
| `internal/middleware/bearertest/isolation_test.go` | The test-only bearer resolver is not in `cmd/server`'s dependency graph |
| `internal/model/entity/schema_test.go` | Every writable entity field has a column in the baseline DDL, and every baseline table is claimed by an entity |
| `internal/service/sync_svc/natural_key_schema_test.go` | `hasNaturalKey` and the kinds listed in `sync_objects.live_natural_key` are the same set |
| `internal/repository/sync_repo/guard_test.go` | Statements against `sync_objects` / `sync_avatars` still go through the sync session (`internal/pkg/sqllog`), in this package and anywhere else under `internal/` |
| `internal/guard/plugin_generality_test.go` | Production code names no concrete plugin tag, code language, skill package or content library, and no dependency list carries `simple-intelligent-ui`; self-tests cover violating samples and look-alikes |
| `internal/api/http_golden_test.go` | The committed `/v1/sync/*` (including the 426 version-mismatch envelope), `/v1/engine/*`, device-facts, dispatch-target and healthz response samples still match what the real server emits |
| `deploy/dockerfile_test.go` | The Dockerfile's web stage never uses corepack and never pins a pnpm version of its own: it derives the pnpm version from `frontend/package.json`'s `packageManager`, and runs that derivation once to prove it yields the pinned version |
| `e2e/gotest` | The `go test -json` wrapper `make test-backend` and `test-cover` run through: readable output while the tests run, and on failure a per-package / per-test summary appended after the log, while `go test`'s own exit code (a named signal when killed) still decides the result |
| `frontend/src/__tests__/eslint-guardrails.test.ts` | Colour-token, token-role, structural-line (divider-coloured edge, `divide-*`, field edge — a borderless fill is accepted), native-control, secure-context, Alert-slot and i18n rules fire, at error severity, over `src/` |
| `frontend/src/__tests__/pwa-install.test.ts` | The manifest and `index.html` install metadata are complete; the colours `public/offline.html` and the `index.html` boot shell copy as custom properties equal the pinned package's `tokens.css`, their styles hold no other colour literal, and the manifest / `theme-color` colours are `--background` |
| `frontend/src/__tests__/error-code-contract.test.ts` | `lib/errorCodes.ts` still matches the explicitly numbered Device Flow, passkey and account codes in `internal/pkg/code/code.go` |
| `frontend/src/__tests__/user-code-contract.test.ts` | `lib/userCode.ts`'s alphabet and length still match `internal/pkg/usercode` |
| `frontend/src/__tests__/login-error-contract.test.ts` | `Login.tsx`'s `KNOWN_ERRORS` still matches the `/login?err=` values `auth_ctr` redirects with, and each has copy in both locales |
| `frontend/src/__tests__/desktop-answered-methods.test.ts` | Every `rpcMethods.X` call site that can reach a desktop machine uses a method the desktop host answers; the one declared agentred-only path is still restricted; channel targets still come only from `machineTarget`/`conversationTarget` |
| `frontend/src/i18n/__tests__/locale-parity.test.ts` | Every locale has exactly the same keys |
| `frontend/src/i18n/__tests__/locale-modules.test.ts` | Every per-module locale file is wired into its language bundle, under the key its filename names |
| `frontend/src/i18n/__tests__/language-switch.test.ts` | Switching language actually changes the copy |

Two properties make these worth having, and both are easy to get wrong:

1. **They load the project's real config**, not a copy inlined in the test. A guard that
   builds its own ESLint config can pass while the rule is not wired into the project at all.
2. **They assert both directions.** A violating sample must be reported *and* a compliant
   sample must not. Only checking the first lets a rule that flags everything pass.

When adding a frontend lint guard, **verify the guard fails**: comment the rule out of
the config, watch it go red, then put it back. An unverified guard is worth the same as
no guard.

### The HTTP contract samples

`internal/api/` is the truth for the HTTP contract, and the consumer is Go in *another*
repository — the desktop app hand-writes a mirror of these structs in
`internal/service/server_svc/`, so there is no package to publish it through.
`internal/api/http_golden_test.go` therefore pins this side of it: it drives the **real**
server (real route tree, middleware, controller and service; only the repositories are
mockgen mocks, with sqlmock behind the transaction) and records each response
byte-for-byte into `internal/api/testdata/http-samples/`. The set covers `/v1/sync/*`
(including the 426 version-mismatch envelope), the account-engine boundary, device facts, the
dispatch plan and healthz's reported sync version: browser views keep their masked credential
shape, the Device JWT engine snapshot carries provider metadata, engine profiles
and the caller's own per-runtime CLI paths but **no key**, and the provider lease
(`POST /v1/engine/leases`) is the one engine response that carries a plaintext key, issued
only to an agentred. The console's device order and labels (`GET /v1/engine/device-prefs`),
device facts (`/v1/devices/facts`), `GET /v1/workspace/dispatch-target`,
`GET /v1/workspace/session-issues` and `GET /v1/workspace/session-relations` are recorded too. So are the plugin endpoints (`/v1/plugins/preview`, `install`, `enable` and `ui`, with
their stale-preview and invalid-manifest answers) and the custom market source
catalog, fetched from a local TLS server through the test seams of `plugin_ui_svc.Config`.

Regenerate after any change to a request/response struct:

```bash
HTTP_GOLDEN_WRITE=1 go test ./internal/api/ -run TestWriteHTTPGoldenSamples
```

Writing is gated on that variable, so `go test ./...` never writes to disk; the freshness
guard always runs and re-records into a temp directory to compare. The file's own comment
owns the rest — which endpoints are covered, and which values in a sample are contract
versus incidental to one recording.

## i18n tests are not optional

`locale-parity` catches a missing key. It cannot catch the more dangerous failure:
i18next resolving a language to a *different* one and silently serving the fallback.
That is what `language-switch.test.ts` is for — it asserts on `resolvedLanguage` and on
the actual return value of `t()`, because `i18n.language` can say `zh-CN` while every
string on screen is still English. See [design.md](design.md#i18n).

## Running

```bash
make test                                        # backend + frontend, the default gate
go test -run TestExchangeToken ./internal/service/device_svc/...
cd frontend && pnpm test src/i18n                # narrow vitest
cd frontend && pnpm exec vitest                  # watch mode
make e2e                                         # see e2e/README.md
```

`make test` uses the standard Go test runtime. Run `go test -race ./...` explicitly when
changing concurrent state machines, session storage, relay fanout or connection lifecycles;
it is a focused diagnostic rather than a default CI gate.

### 模拟「Redis 不可用」时别付真实拨号退避

停掉 miniredis 来验「连不上时怎么降级」的用例，客户端要带 `DialerRetryTimeout: time.Millisecond`
（`testutils.Redis` 已经这样建）。go-redis 默认每次拨号之间等 100ms，一个命令按 `MaxRetries`
重试四轮就是 400ms～1.7s；这批 fail-closed 用例曾占掉后端测试近一半的串行时间
（middleware 15.3s、credstore 6.8s、credentials_ctr 5.2s、auth_svc 5.1s），把间隔压到 1ms
之后合计不到 3 秒。要验的是降级结果，不是拨号间隔；重试次数保持默认，命令级重试路径照常出现。
