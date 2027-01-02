# Architecture

## Layers and dependency direction

```
api/ (request+response structs, router)
        │
        ▼
controller/*_ctr/     thin — validate, call service, return
        │
        ▼
service/*_svc/        business logic; depends on repository INTERFACES
        │
        ▼
repository/*_repo/    data access; db.Ctx(ctx)
        │
        ▼
model/entity/*_entity/   rich entities: Check(ctx), IsActive(), state transitions
```

Dependencies flow **downward only**. Two consequences that get violated first:

- `internal/pkg/*` is a cross-cutting layer (credstore, session, usercode, wireversion, code, sqllog).
  It may be imported by anything above it and must **never import service or repository**.
  If a `pkg` package needs business data, the dependency is backwards — pass the data in.
- Service depends on the repository **interface**, never the struct. That is what makes
  mockgen injection possible. CRUD stays behind those interfaces; services that own an
  atomic workflow may orchestrate repository calls with `db.Ctx(...).Transaction` and
  `db.WithContextDB`.

An atomic workflow shared by several services belongs **below** them, in one repository-layer
package that none of them owns — see [The shared sync-object write
channel](#the-shared-sync-object-write-channel).

Prefer domain-owned `<domain>_entity`, `<domain>_repo` and `<domain>_svc` packages. Do not
grow an unrelated domain merely to avoid adding the package that owns a new concept.

## Shared frontend packages

The Go dependency boundary above does not prohibit the frontend's two narrow,
cross-repository package dependencies:

- `@agentre-hub/agentre-ui` owns host-neutral components, view contracts, pure
  presentation helpers, shared copy and design tokens rendered by both the desktop and
  this web frontend.
- `@agentre-hub/agentre-wire` owns the generated TypeScript codec and contracts for the
  agentre ↔ agentred protocol. It remains separate from the React package.

Their source lives under `../agentre/frontend/packages/`; this frontend consumes built
packages pinned to immutable Git commits in `frontend/package.json`. Never point a
dependency at a branch or an unpushed local checkout: a standalone server build and CI
must resolve exactly the same source.

Before adding or substantially changing a component, view contract or pure presentation
helper, search this frontend and `../agentre/frontend/packages/agentre-ui`. A concept
rendered by both hosts has one implementation in the shared package. If a duplicate
already exists here, do not keep synchronizing it: first add and push the tested shared
implementation from the owning `agentre` repository, then update this repository's pin,
switch imports and delete the local component, types, styles, copy and tests that only
covered the duplicate.

This repository continues to own its account shell, React Router integration, HTTP and
CSRF/session clients, relay transport, data fetching and adapters. Those dependencies
enter shared components through props, ports or live-state hooks; they never enter the
shared package as `@/` imports or web/desktop conditionals. An optional capability with no
port renders no affordance. Code with merely a similar name but a different product
contract stays host-owned.

Shared behavior is tested in the owning package. This host separately tests its adapter,
data mapping and rendered integration, then runs the normal frontend lint, test and build
gates. The exact extraction and independent cross-repository commit order is summarized
in this repository's [`AGENTS.md`](../AGENTS.md#non-negotiables).

## The singleton + Register pattern

Repositories are swapped for mocks in tests, so they are addressed through a package-level
accessor rather than constructed at the call site:

```go
// internal/repository/user_repo/user.go
type UserRepo interface {
	Create(ctx context.Context, u *user_entity.User) error
	Find(ctx context.Context, id int64) (*user_entity.User, error)
}

var defaultUser UserRepo

func User() UserRepo          { return defaultUser }
func RegisterUser(i UserRepo) { defaultUser = i }
func NewUser() UserRepo       { return &userRepo{} }

type userRepo struct{}
```

`cmd/server/main.go` wires the real implementation once at startup
(`user_repo.RegisterUser(user_repo.NewUser())`); a test calls `RegisterUser` with a mock.

Services follow the same shape, minus `Register` where nothing needs to swap them:

```go
// internal/service/user_svc/user.go
type UserSvc interface {
	FindOrCreateFromGithub(ctx context.Context, p GithubProfile) (*user_entity.User, error)
}

type userSvc struct{}

var defaultUser = &userSvc{}

func User() UserSvc { return defaultUser }
```

Services that need startup configuration expose `SetDefault(...)` (or another narrow
setter such as `user_svc.SetGate`) and are wired in `bootstrap.RegisterDefaults`.
`cmd/server/main.go` separately installs the configuration-free `engine_svc` default
before cago starts.

## The shared sync-object write channel

Everything the server writes into `sync_objects` itself — the console's organization,
project and issue-board pages, engine profiles, providers, device prefs, CLI paths,
custom model prices, session–issue links, automations, and `agrctl` — goes through one channel in **`internal/repository/orgwrite`**:

```go
orgwrite.WithTx(ctx, userID, func(ctx context.Context) error { … })   // one write
orgwrite.WriteRow(ctx, userID, row)                                   // the row half
orgwrite.WithBatch(ctx, userID, fn)                                   // many writes, one commit
orgwrite.Broadcast(ctx, userID, version)                              // after the commit
```

It lives in the repository layer, **below every service**, because the callers are spread
across `workspace_svc`, `engine_svc`, `issue_svc` and `ctl_svc` and none of them may own
the shared code. Two consequences:

- **It must not import a service package.** Its one outbound edge — the post-commit
  broadcast — is a registered `orgwrite.Broadcaster` that `bootstrap.RegisterDefaults`
  points at `accountchan_svc.BroadcastBestEffort`.
- **The rules it enforces stay with it**: lock the account sequence row before any object
  row, `WithBatch` joins the outer transaction, version allocation inside the transaction,
  broadcast only after the commit, one broadcast per batch with the highest version,
  `AfterCommit` callbacks only after a successful commit, rollback on any error. Moved
  code moves its comments; see the file for the reasoning.
- **It never sees a payload in its logs.** It writes through `sync_repo`, whose session
  strips values from the statement gorm prints (see
  [Database access](#database-access)); no path here logs a payload directly.

**Cross-service calls go through interfaces.** `engine_svc`, `workspace_svc` and
`sync_svc` never call each other's package-level functions; a service that needs another
domain's behaviour declares a narrow port on its own side (see `sync_svc/ports.go`, or
`workspace_svc.DaemonOnlineChecker`), and `bootstrap.RegisterDefaults` installs the
implementation. Only type names may cross those three packages, which is what lets them
pass each other's inputs and results. `internal/repository/orgwrite/guard_test.go` parses
imports and selector use to enforce both halves, and `internal/bootstrap/cago_test.go`
proves every port is actually installed — a missing registration fails the build's tests
rather than silently skipping a write, a broadcast or a lease revocation.

## Rich entities

Business rules that concern **one entity** live on the entity, not in the service.
`Check(ctx)`, `IsActive()`, state-machine transitions — all entity methods. The service
orchestrates across entities and repositories; it does not re-implement their invariants.

Not suitable for an entity: anything crossing entities, or needing an external service.

## Database access

```go
db.Default()                  // the *gorm.DB
db.Ctx(ctx)                   // context-aware — picks up an in-flight transaction
db.WithContextDB(ctx, tx)     // put a transaction into ctx
db.RecordNotFound(err)        // not-found check
```

Repositories always use `db.Ctx(ctx)`, never `db.Default()` — that is what makes them
compose inside a transaction:

```go
err := db.Ctx(ctx).Transaction(func(tx *gorm.DB) error {
	ctx = db.WithContextDB(ctx, tx)   // subsequent db.Ctx(ctx) now use tx
	if err := user_repo.User().Create(ctx, u); err != nil {
		return err
	}
	return user_identity_repo.UserIdentity().Create(ctx, ident)
})
```

A repository that reaches for `db.Default()` silently escapes the transaction.

**SQL statements are logged with placeholders only, for every table.** gorm's logger and
its OpenTelemetry plugin print the statement with every value on failure, above the slow
threshold, or at `Info` in debug mode. `internal/pkg/sqllog` wraps the dialector's
`Explain` for the default database and every `dbs` entry at startup, right after cago opens
the database and before the migrations, so no per-repository work is needed. Statements,
results, error values and locking are untouched — only the printed text changes; MySQL
error text in the log is cleaned by error number, while the caller's error value stays the
driver's. `sqllog.Session(ctx, sqllog.Row{…})` remains the entry point for
`sync_objects` / `sync_avatars`: it adds `table`, `userId` and
`syncId`/`kind`/`rowId`/`contentHash` to the log context, so the line still answers *which
row* and *which statement* without the values. See
[observability.md](observability.md#sql-statements).

### Column collations are part of the contract

A collation decides what "equal" means, so on any column that a `WHERE`, a `JOIN` or a
unique key compares, it is a behavioural choice, not formatting. Pick it explicitly:

| Kind of value | Collation | Why |
| --- | --- | --- |
| Opaque identifiers, hashes, bearer credentials — `sync_id`, `*_fingerprint`, `session_id`, `device_code`, `refresh_token_hash`, `content_hash`, `provider_uid`, enum-ish `kind` | `utf8mb4_0900_bin` | Two values differing in any byte are two different things. Folding them merges distinct records and widens credential matching. |
| Identifiers a human types — `email`, `user_code` | `utf8mb4_0900_as_ci` | Case must not matter: one mailbox is one account, and a code typed lowercase must still match. |
| Text that is only stored and displayed — `display_name`, `name`, `platform`, `version`, `user_agent`, `ip`, `path`, `content_type` | *(table default `utf8mb4_0900_ai_ci`)* | Never compared, so the choice is inert. Leaving it unset marks it as "not load-bearing". |

Two traps, both of which produced real bugs in the PostgreSQL→MySQL move:

- **Only use the `utf8mb4_0900_*` family.** `utf8mb4_bin` and `utf8mb4_general_ci` are
  `PAD SPACE`, so they ignore trailing spaces — `'x'` equals `'x '`, and two `sync_id`s
  differing only by a trailing space collide on the unique key. Every `_0900_` collation is
  `NO PAD`, which is what PostgreSQL `text` does.
- **`ai_ci` is not "case-insensitive", it is also accent-insensitive.** As an email
  collation it makes `e@x.c` and `é@x.c` the same address. `as_ci` is the case-only tier.

Columns compared against each other must share a collation, or MySQL raises *illegal mix of
collations* at query time: `devices.fingerprint`, `sync_objects.agentred_fingerprint`,
`agent_session_saves.device_fingerprint` and `device_flow_codes.client_fingerprint` are one
such group; `users.email` and `user_identities.email` are another.

## Routing and auth shapes

`internal/api/router.go` is the one place the whole route tree is visible, and the
middleware groups are the authorization model:

| Group | Middleware | Used by |
| --- | --- | --- |
| Public | — (some endpoints add per-IP rate limits) | healthz, GitHub OAuth authorize/callback, passkey login, the automation webhook ingress (per-IP plus per-token limits) |
| Device flow | `AttachOAuthErrorFields()` (+ `AuthorizePerIPLimit`) | `authorize`, `token`, `refresh` |
| Admin console | `SessionAuth()` + `CSRF()` + `RequireAdmin()` | every `/v1/admin/*` route (browser-session admin only; no device or personal token) |
| Browser session | `SessionAuth()` + `CSRF()` | logout and session management, passkey registration/management, device pending/approve/deny and relay ticket, `/v1/engine/*` browser CRUD (providers, engine profiles, device prefs, device CLI paths; see [Engine profiles, devices and dispatch](#engine-profiles-devices-and-dispatch)), `/v1/stats/*`, `/v1/model-prices*` (see [Custom model prices](#custom-model-prices)), `GET /v1/market/official` and `GET /v1/market/sources/:sync_id`, `/v1/port-forwards/links` |
| Either credential | `SessionOrDeviceAuth(bearer)` — enforces CSRF on the session branch for unsafe methods | `/v1/auth/me`, workspace/organization/project APIs (including `GET /v1/workspace/engine-profile-availability` and the automation definition endpoints `GET /v1/workspace/automations`, `GET /v1/workspace/automations/detail`, `POST /v1/workspace/automations{,/update,/delete,/toggle}`), `GET /v1/devices/facts` and `GET /v1/devices/:id/facts`, `/v1/agent-sessions/read`, `/v1/saved-sessions/{delete,cleanup,cleanup/preview}`, import APIs, personal-token management (`POST`/`GET /v1/personal-tokens`, `POST /v1/personal-tokens/:name/rotate`, `DELETE /v1/personal-tokens/:name`; `personal_token_svc` further limits these to a browser session or a `cli` device and answers 403 to every other caller) |
| Plugins with an interface | `SessionOrDeviceAuth(bearer)` + `RequireDesktopOrSession()` + `deviceSyncVersion()` | `POST /v1/plugins/{preview,install,enable}`, `GET /v1/plugins/ui`, `GET /v1/plugins/files/:sha256`: the console (browser session) and the account's desktops; see [Plugins with an interface](#plugins-with-an-interface) |
| Webhook management | `NoStore()` + `SessionOrAccountAuth(accountBearer)` + `RequireDesktopOrSession()`; CSRF and origin check on the session branch | `POST /v1/automations/webhook`, `…/webhook/rotate`, `…/webhook/secret`: the console (browser session) and the account's desktops; `cli` devices and personal tokens get 403 before the body is bound. Every response — including 401, 403 and 429 — carries `Cache-Control: no-store`, because it carries the webhook address (the token in it *is* the credential) |
| Public webhook ingress | `NoStore()` + per-IP and per-token-digest rate limits only: no auth, no CSRF, no CORS | `POST /v1/automations/hook/:token` (see [Automation webhooks](#automation-webhooks)); non-POST methods on that path answer 405 with `Allow: POST` |
| Account caller (session, device or personal token) | `SessionOrAccountAuth(accountBearer)` + `RequireScope(…)` per sub-group; same CSRF rule as `SessionOrDeviceAuth` on the session branch | `GET /v1/personal-tokens/self` (no scope; `personal_token_svc.Self` answers 403 to every caller that is not a personal token, 404 if its row is gone — returns `{item, peer_fingerprint}` — the personal-token shape for the calling token, which `agrctl whoami` uses, plus the initiator fingerprint its sessions are recorded under, which `agrctl list sessions --mine` uses); `GET /v1/devices` (`read` or `chat`); `GET /v1/workspace/dispatch-target`, `GET /v1/agent-sessions`, `…/transcript`, `…/attention-count`, `GET /v1/automations/runs`, `GET /v1/automations/last-runs` (`read` or `chat`; the automation run reads are the same shape as the workspace reads — browser session, device or personal token); `POST /v1/saved-sessions` (`chat`), `POST /v1/automations/run` (no scope; the group adds `RequireDesktopOrSession`, so `cli` devices and personal tokens get 403 — it queues a remote trigger for the automation's execution device and therefore spends the user's money, while agrctl's account mode goes through the ctl resource route and its `resources:write` scope instead); `PATCH /v1/devices/:id`, `POST /v1/oauth/token/revoke`, `POST /v1/devices/upgrade` (`devices:write`); `GET`/`HEAD /v1/attachments/:sha256` (`read` or `resources:write`) and `PUT /v1/attachments/:sha256` (`resources:write`, raw body ≤ 25 MiB, content-addressed under `<data>/attachments/<account>/<hash[:2]>/<hash>`, sharing the per-account storage quota with hosted git repositories). `RequireScope` only constrains personal tokens; sessions and devices (including `cli`) pass. Refusal is 403 with the exact text `token lacks scope <scope>` (in both `msg` and `error`). Upgrade is further refused (403) for desktop/agentred device tokens; a `cli` device may also revoke any device on the account |
| Account Bearer, no executors | `AccountBearerAuth(accountBearer)` (+ `DenyCLIAndTokens()` and `SyncVersion()` on the sync group) | `/v1/sync/*`, `/v1/engine/snapshot`, `POST /v1/engine/leases`, `POST /v1/devices/facts`, `POST /v1/devices/self/plugins/:sync_id/{tool-allow,people}`, `POST /v1/automations/runs` and `POST /v1/automations/inbox/{claim,ack}`: `cli` devices and personal tokens get 403 before the body is bound; sync push, local-path reports, avatar uploads, automation run reports and inbox claim/ack also refuse every non-desktop device (`RequireDesktop`) (leases are further limited to `agentred`, facts reports to `desktop` and `agentred`, by the service; the automation run report body is capped at `syncwire.AutomationReportRequestLimit`, 2 MiB → 413). The automation run report is deliberately **not** in the sync-version group (see the list below): only the endpoints named there compare the contract version. `POST /v1/engine/leases` is its own group so every response, including 401/403/429, carries `Cache-Control: no-store`, and it is rate limited per authenticated device. `POST /v1/ctl/resources` and `POST /v1/ctl/automation-run` (no deny): the personal-token scope (`read` or `chat` for list/get — the send flow resolves agent/project/provider through it — `resources:write` for writes, previews and `automation-run`) is checked by `ctl_svc` from the caller kind; device callers (agentred, desktop, `cli`) behave as before |
| Model catalogue read | `SessionOrAccountAuth(accountBearer)` + `DenyCLIAndTokens()` + the sync version check for devices | `GET /v1/model-catalog` (see [Model catalogue](#model-catalogue)): browser session, desktops and agentred; `cli` devices and personal tokens get 403 |
| Account usage read | `SessionOrAccountAuth(accountBearer)` + `RequireDesktopOrSession()` + the sync version check for devices | `GET /v1/usage/overview`, `GET /v1/usage/bill` (see [Token usage and bills](#token-usage-and-bills)): browser session and the account's desktops; agentred, `cli` devices and personal tokens get 403 |
| Desktop-minted child (device Bearer, desktop only) | `AccountBearerAuth(accountBearer)` + `DenyCLIAndTokens()`; `device_svc.MintCLIChild` re-checks the caller row is an active `desktop` of that account | `POST /v1/devices/cli-children` body `{fingerprint, name}` → `{access_token, token_type, expires_in, refresh_token, refresh_expires_in, device_id}` (same shape as the Device Flow token response). Creates a `cli` device with its own fingerprint and `devices.parent_device_id` = the calling desktop; no browser approval. `cli` devices and personal tokens get 403 before the body is bound, other kinds (agentred, web) get 403 from the service; the child fingerprint may not equal the caller's or belong to any other device (409), the same fingerprint from the same desktop re-issues (old token chain dropped), and every mint revokes the desktop's other active children, so a desktop has one `cli` device at a time. `GET /v1/devices` reports the parent as `parent_device_id` and the console lists the child under that desktop. Revoking a desktop (self-revoke or console) also revokes all its active child `cli` devices |
| Device access token | `DeviceJWT(bearer)` | `/v1/relay/daemon`, `/v1/credentials/introspect` (+ per-account rate limit) |
| Relay client | `RelayClientJWT(credentials, tickets)` | `/v1/relay/client`; accepts native device access tokens, personal tokens, and browser session-derived short-lived relay tickets (opaque, recorded in Redis by `credstore`, one connection per ticket) |
| Port-forward authorize | own session check in `portforward_ctr.Host.Authorize` (redirects to `/login` instead of 401; GET, so no CSRF) | `GET /v1/port-forwards/authorize` |
| Forward host | `portforward_ctr.Host.Dispatch`, installed with `engine.Use` **before** every other route — forward session, not the console session | every request whose Host is under the port-forward domain from the admin console's network settings |

**Admin console.** `internal/api/router.go` calls `internal/api/router_admin.go`, which mounts
every `/v1/admin/*` route as its own group: `SessionAuth()` + `CSRF()` + `RequireAdmin()`. It
never uses `SessionOrDeviceAuth` or another Bearer-accepting middleware, so a device access
token or a personal token cannot become admin authority (decision 7); only a browser session
of an admin whose account passes the gate reaches a handler, and writes also pass CSRF.
`RequireAdmin` puts the acting admin (id, name, email and request IP) into the request context
for the audit entry. `internal/api/router_admin_test.go` enumerates every registered
`/v1/admin/*` route and fails when one is not declared in its table, or when a write row does
not name the audit action it records.

**Sync contract version.** Ten endpoints require the
`syncwire.HeaderContractVersion` header from every caller: `POST /v1/sync/push`, `GET /v1/sync/pull`,
`POST /v1/sync/local-paths`, `POST` and `GET /v1/sync/avatars`, `GET /v1/engine/snapshot`,
`POST /v1/engine/leases`, `POST /v1/devices/facts` and
`POST /v1/devices/self/plugins/:sync_id/{tool-allow,people}`. The five `/v1/plugins/*`
endpoints (the file read included), `GET /v1/model-catalog`, `GET /v1/usage/overview` and
`GET /v1/usage/bill` require it from a device only (`deviceSyncVersion` in `router.go`): the
console ships with the server and sends no version. `middleware.SyncVersion()` compares
the header with `syncwire.ContractVersion` through `syncwire.CheckVersion`; it never reads
the body and does no trimming, prefix or semver matching. The order is auth →
`DenyCLIAndTokens` → version → binding for the reads, auth → `DenyCLIAndTokens` →
`RequireDesktop` → version → binding for the three uploads, and version before the per-device
lease limit and the facts-report body limit. A missing, empty or different version therefore
answers HTTP 426 with `syncwire.CodeVersionMismatch` and
`{"code":…,"msg":…,"data":{"server_version":…,"client_version":…}}`; `client_version` is `""`
when the header is absent. A version refusal on the lease endpoint still carries
`Cache-Control: no-store` and consumes no quota, and an oversized facts report is refused
with 426 before its body is read. `GET /v1/devices/facts`, `GET /v1/devices/:id/facts`, the
console, login, token, `/v1/ctl/resources` and relay routes are not versioned.
`GET /v1/healthz` always reports the server's version in `sync_version`
(`syncwire.HealthzVersionField`), independently of database or Redis health.

Device access tokens are opaque random strings. The server stores only their sha256 digest
(`device_tokens.access_token_hash`), and every Bearer in the three groups that accept one goes
through the same `middleware.BearerResolver` — in production `device_svc.ResolveBearer`, which
reads MySQL only. A token is valid while its digest exists, its row's `access_expires_at` is
still in the future and its device is active. That expiry is written on the row when the token is
issued or rotated, from the access-token TTL in force at that moment, so changing the setting
later neither extends nor shortens tokens already issued; the row's `revoked_at` is not
consulted, so a token rotated out by a refresh keeps working until it expires. Revoking the
device therefore invalidates all of its tokens at once, and `connguard` closes already-open relay
connections on the next heartbeat by re-checking the device. Unknown, expired and revoked tokens
all answer 401; a failure to resolve answers 500, and Redis being down changes neither verdict.

Refresh tokens are single-use, and presenting a rotated one revokes the whole chain — except when
the reply that carried its successor was lost. For `refreshRetryWindow` after the rotation, and only
while that successor has not been rotated itself, the old token is accepted once more: the successor
is revoked and a new pair issued. If the successor had in fact been delivered, its holder's next
refresh presents a revoked token without a live successor and the chain is revoked as a replay.
Losing the race against a concurrent refresh answers 500, not `invalid_grant`, so the client keeps
its login and retries.

Personal tokens are long-lived, scoped credentials for external tools. The plaintext is
`agr_pat_` followed by 32 random bytes in unpadded base64url; it is returned once, by create or
rotate, and the server stores only its sha256 digest (`personal_tokens.token_hash`). A token
resolves through `personal_token_svc.ResolveBearer` (MySQL only) to a principal with kind
`personal_token`, `DeviceID` 0, handle `pat:<id>`, its scopes (`read`, `chat`, `approve`,
`resources:write`, `devices:write`, `git:read`, `git:write`), its name, and its own peer fingerprint. That fingerprint is
generated at creation and kept across rotation; it is not the fingerprint of the device that
created the token. A token is valid while its row exists (delete is the revocation) and
`expires_at` is 0 (never) or still in the future; rotation replaces the digest, so the old secret
stops resolving at once. Only the composite `auth_svc.CredentialResolver` knows personal tokens
(devices first, then personal tokens, then Redis credentials), so they are accepted by
`/v1/relay/client` and can be introspected, but `DeviceJWT` and `SessionOrDeviceAuth` still turn
them away. The HTTP routes a personal token may reach are exactly the ones in the "Account caller"
and `/v1/ctl/resources` rows above, resolved by `accountBearer` (devices, then personal tokens; no
relay tickets or server credentials); every other route still answers it 401. On the relay `connguard` re-checks a `pat:` handle against the row on every heartbeat
and closes the connection when the token is deleted, rotated or expired. The server does not
enforce scopes on relay RPCs; agentred does, from introspection.

`POST /v1/credentials/introspect` lets a caller that already holds its own device access
token ask the server about a **different** token it was just handed (by the peer it is
authenticating inbound): a device access token, a personal token, a relay ticket or a
server-own credential. It resolves through `auth_svc.CredentialResolver` (the same
resolver `/v1/relay/client` uses) and answers with `account_id`, `device_id`, `kind`,
`peer_fingerprint` and `expires_in` (remaining seconds; 0 for a personal token that never
expires), plus `scopes` and `token_name` for a personal token only, and only when that token
belongs to the caller's own account; unknown, expired, revoked and
cross-account answers are all the one `code.CredentialInvalid` (HTTP 400) — deliberately not
401, so a client can tell "my own credential is bad" from "the token I was asked to vouch
for is bad". When the credential store itself cannot be read (Redis down), the answer is 503
(`code.ServerError`), which callers treat as "account server unreachable" rather than as an
invalid-token verdict. Introspecting a relay ticket does not consume its one-time connect
claim.

Cookie-authenticated writes clear CSRF in every console group: a Bearer caller carries no
cookie and is exempt, a session caller is not. The forward host is not a console group at
all — it never sees the console cookie — see the trust boundary described next.

CSRF token possession is not the only judge of a cookie-authenticated write: `middleware.CSRF`
and the session branch of `SessionOrDeviceAuth` both also require `Sec-Fetch-Site` to be
`same-origin` or `none`; when a caller omits that header they fall back to `Origin`, which must
equal one of `allowedOrigins` — `router.go` passes `cfg.ConsoleOrigins()` for both: the console's
own origin (derived from `public_url`) plus the configured `webauthn.origins`, the same list
WebAuthn's Relying Party check uses (there is no separate "allowed origins" config). Either
header missing, or neither matching, answers the same 403 as a missing CSRF token; a Bearer
caller carries neither header and is unaffected, same as the CSRF token check.

The session cookie's own name depends on the deployment: `auth_svc.AuthSvc.CookieName()` is the
one place that decides, and every reader (`middleware.sessionPrincipal`, `auth_ctr`,
`passkey_ctr`, `device_ctr`) and every writer/clearer (`session.SetCookie`/`session.ClearCookie`)
goes through it — nothing else hardcodes the name. `bootstrap.RegisterDefaults` calls
`AuthSvc.SetSecureCookies(!cfg.InsecureCookies)` once at startup (the same `InsecureCookies` fact
that drives `Secure`), so under https it is `session.HostCookieName` (`__Host-server_session` —
`__Host-` requires `Secure`, `Path=/`, no `Domain`, exactly what `SetCookie` already sends), and
under http (dev) it stays `session.CookieName` (`server_session`). Only the name in effect is
read, so switching a deployment between http and https logs out every session. `session.ClearCookie` derives `Secure` from the name's `__Host-` prefix
rather than taking it as a parameter, because browsers reject a `__Host-` `Set-Cookie` without
`Secure` — logout must still actually clear the cookie under both deployments.

### Who the client IP is

Per-IP rate limits (`middleware.byIP`), the audit log and the login IP shown in `/account`
all read `ginctx.ClientIP`, the one place that answers "which IP is this request from". It
believes `X-Forwarded-For` only when the request's peer address is in the trusted-proxy list
of the admin console's network settings (`runtimesettings.Values.TrustedProxies`; empty, the
default, trusts nobody and uses the peer address, and the list is re-read on every request, so
a save applies to the next one). When
the peer is trusted the helper walks `X-Forwarded-For` from right to left, skipping trusted
hops, and returns the first untrusted valid address — a header sent by an untrusted peer, or
a chain whose every entry is trusted, falls back to the peer address. gin's own proxy trust
is switched off when the router is built (`ForwardedByClientIP = false`, no trusted
proxies), so no other code path can believe that header, and the settings validator refuses
entries that are neither an IP nor a CIDR. Only the deployment topology knows the right
list: an ingress or reverse proxy in front makes it mandatory, because otherwise every user
collapses into the proxy's one address.

### The port-forward trust boundary

A port-forward mapping is served at `<prefix>.<base_domain>`, or at `<prefix>-fw.example.com` when the setting is
written `*-fw.example.com`. The second form keeps the prefix and the suffix in one DNS label,
so a certificate for `*.example.com` covers it; `portforward_svc/domain.go` is the only place
that builds or recognises either form. The prefix is a stable 12-character lowercase base32
string per `(device_id, mapping_id)`, allocated by `POST /v1/port-forwards/links` (browser session +
CSRF; ownership through `device_svc.OwnedDevice`, so a foreign, revoked or missing device
answers the identical 404). `portforward_svc.Links` returns the same prefix on repeat calls
(`port_forward_links`, unique key `uk_pfl_device_mapping`) and keeps the row when the mapping
disappears on the device. The forward URL's scheme and port follow `server.public_url`. An
unset `base_domain` turns the feature off: allocation answers `code.PortForwardLinksUnavailable`
(503) and nothing dispatches on Host.

**Host dispatch.** `Router` installs `portforward_ctr.Host.Dispatch` with `engine.Use` before
it registers anything, so the dispatcher heads the chain of every console route and of the SPA
`NoRoute` fallback (`Use` rebuilds it). A request whose Host (port ignored, case-insensitive) is
`base_domain` or ends in `.<base_domain>` (with `*-fw.example.com`: every name under
`example.com` except `server.public_url`'s host, because the gateway then has to route
`*.example.com` here; a name without the suffix answers 404) is handled there and aborted: console handlers,
`SessionAuth`, CSRF and the SPA never run. A label that is not a well-formed prefix answers the
same 404 as "not your device". `Router` also turns off gin's `RedirectTrailingSlash`, which
gin applies before any middleware and would otherwise 301 a forwarded path that differs from a
console route only by a trailing `/`. cago's own `GET /health` and `GET /metrics` are registered
before `Router`, so they still answer on the forward host; a forwarded app's own paths with
those names are unreachable, like `/__agentre/`.

**Forward login.** The console cookie is host-only and never reaches the forward host, so the
forward host has its own ticket. A request without a valid one gets, for a top-level
navigation, a 302 to `<public_url>/v1/port-forwards/authorize?prefix=…&return=<path+query>`;
anything else a plain 401. What counts as a top-level navigation: if the request carries any
`Sec-Fetch-*` header, only `GET` + `Sec-Fetch-Mode: navigate` counts (`Accept` is ignored); if
it carries none at all — real for http origins that are not `localhost` — it falls back to a non-upgrade `GET` whose `Accept` (all lines) accepts the `text/html` media
type with `q` > 0 (`*/*`, `text/html;q=0`, a missing `Accept`, `application/json`, an
`Upgrade` request and non-`GET` all answer 401). That fallback can
be forged by a script that sets `Accept` explicitly, but the resulting 302 only points at the
console's `authorize` and is cross-origin, so the script cannot read the result. `authorize` sends a browser without a console session to `/login?next=<itself>`; for a
prefix the account owns it stores a one-shot code in Redis (`pf_code:*`, 60 s, `GETDEL`, bound
to prefix + console session id) and 302s to `<prefix>.<base_domain>/__agentre/callback`; for a
foreign or unknown prefix it answers 404 and issues nothing. The callback redeems the code
(invalid, used, expired or issued for another prefix → 400 plain text, no cookie), stores a
forward session (`pf_session:*`) and sets `__Host-agentre_fw` (https: host-only, `Path=/`,
`Secure`, `HttpOnly`, `SameSite=Lax`; http/dev: `agentre_fw` without `Secure`, the same
`InsecureCookies` decision as the console cookie), then 302s to `return` — only a relative
path with a single leading `/` survives, anything else becomes `/`. `/__agentre/` on the
forward host belongs to the server.

**Every forwarded request**, in order: forward session valid for **this** prefix → the console
session it was issued from still exists (`session.Store.Exists`, which does not slide its TTL)
→ the account gate (`user_svc.Gate`) admits the account; a blocked account is treated as
signed out → the prefix's link belongs to that account → `OwnedDevice` → the device is online →
`Forwarder.Acquire` by mapping id. Console logout, session expiry or device revocation
therefore bite on the next request. Before the request is handed to the shared proxy
(`agentre/pkg/wire/portforwardhost`, which copies `Cookie` and `Authorization` through) the
server deletes `Authorization` and removes only its own forward cookie from the `Cookie`
header; the app's own cookies, path and query pass through unchanged. The forward origin is a
different origin from the console, so it cannot read console responses or obtain a CSRF token,
and its same-site writes to the console are stopped by the `Sec-Fetch-Site` / `Origin` check
above.

**Accepted residual risks of forwarding.** Recorded here only; no UI shows them.

1. The forward domain and the console are the same *site*, so anything browsers key by site
   (`SameSite`, some partitioned caches and storage) does not separate them. Only a separately
   registered domain would.
2. A forwarded app can set a cookie with `Domain=` for the shared parent domain and affect any
   same-site cookie that does not use the `__Host-` prefix.
3. Declaring a mapping authorizes it: a mapping can use the device as a way into its network.
   That equals the terminal access the device's account already has, and holds only while the
   device's own account is the only one that can declare. Re-evaluate it before opening the
   console to teams.
4. On http (dev) neither `__Host-` nor `Secure` applies and browsers send no `Sec-Fetch-*`, so
   only origin isolation and the `Origin` check remain.

The route-tree tests in `internal/api/portforward/forward_test.go` drive all of this through the
real router, session store and SPA fallback.

**Anonymous app shares (`app_shares`, `app_share_contents`).** Shared apps use a disjoint
subdomain label format (`s-<20 lowercase base32 chars>`) that can never satisfy the 12-character
port-forward prefix check (and vice versa). `Host.Dispatch` branches share labels into
`portforward_ctr.ShareHost` *before* the port-forward login path, leaving account-authenticated
forwarding untouched; share hosts never read or set console or port-forward cookies, and
`/__agentre/callback` is rejected on them.

Every share visit checks availability first: unknown prefix, closed share, expired share,
blocked owner account (`user_svc.Gate`), removed device (program shares), deleted/tombstoned
web apps and apps that do not allow sharing all return the identical 404 static page (`noindex`,
`no-store`, zh/en by `Accept-Language`, no account or device info); a failed lookup refuses too.

Whether an app allows sharing is the app's own `shareable` value, read on every decision
(`app_share_svc/shareable.go`). Program apps use `DeviceApp.Shareable` from the device's last
facts report — still the last report when the device is offline — and are refused when the device
never reported the app. Web apps use the synced `WebAppPayload.Shareable`; an account without
that sync record yet may share, a tombstone may not. A `false` value refuses visits and refuses
creating, reopening, rotating and content updates with `AppShareNotAllowed`; closing and deleting
always work, and the share row is never touched, so the same link works again once the value
returns to `true`.

Program-share requests that are already open (WebSocket, streams, downloads, uploads) are
re-checked every 15 seconds by `portforward_ctr.shareWatch`: one check per share per replica, no
matter how many requests are open. An unavailable share cuts them all; a check that could not be
completed cuts only after four in a row (about a minute). A response that was cut half-way ends as
a broken connection, never as a complete body. A program app's change reaches the server with the
device's facts upload, so visitors lose access at that upload plus at most 15 seconds.

Share visits are rate-limited at two layers
(both configurable in `app_share_svc.Config`): per `(share, client IP)` (default 300/min) plus
a per-share ceiling (default 3000/min), returning `429` + `Retry-After`. Password-protected
shares validate passwords as ≥ 6 runes and ≤ 72 bytes (`AppSharePasswordTooShort` /
`AppSharePasswordTooLong`) and store only a bcrypt hash (`password_hash`) and version
(`password_version`); `POST /__agentre/share-auth` counts attempts atomically in Redis (Lua
script with guaranteed expiry) against `ginctx.ClientIP(c)` *before* running bcrypt (5 attempts
in 10 minutes triggers a 10-minute pause; concurrent or excess attempts are refused without
bcrypt; success clears the counter) and sets a host-only `HttpOnly` `SameSite=Lax` cookie
(`__Host-agentre_share` / `agentre_share`) bound in Redis to `(share_id, prefix,
password_version)` so password rotation invalidates existing visitor cookies immediately. Web
shares serve the stored HTML snapshot (≤ 1 MiB, deleted when sharing is closed; its lowercase hex
SHA-256 digest is persisted on `app_shares.content_sha256` and returned as `content_sha256` in
every `/v1/app-shares*` response — empty for program shares and closed web shares — so clients can
detect stale copies without loading HTML for lists) as a complete
document — wrapping fragments that lack `<html>`/`<!doctype>` with lang, charset, viewport,
escaped share title and light/dark base token CSS, and injecting a non-writable `window.ui`
shim (`sendMessage` accessible visitor toast, `openLink` for `http(s)` with `noopener`) before
author scripts — with a strict sandbox CSP (`sandbox allow-scripts allow-forms allow-popups`,
`connect-src 'none'`, `frame-ancestors 'self'`, `X-Content-Type-Options: nosniff`,
`Referrer-Policy: no-referrer`, `X-Robots-Tag: noindex`). Program shares reuse
`portforward_svc.Pool.Acquire` with the share owner's account and mapping, strip
`Authorization`, all Agentre cookies and every inbound `X-Agentre-*` header (also spelled with
`_` or other separators, and when named in `Connection`), inject
`X-Agentre-Visitor: 1`, sanitize upstream `Set-Cookie` headers on share responses (stripping
`Domain` so cookies stay host-only and dropping any cookie using an Agentre cookie name,
leaving existing port-forward responses untouched), and route offline/unreachable failures to a
visitor-safe 503 page with no device or console details. The app access key never passes through
the server: the device drops any inbound copy and adds the key itself, for visitors as well as for
the owner, so a shared app that enforces the key must tell visitors apart by
`X-Agentre-Visitor: 1` (or declare `shareable: false`). `open_count` increments once per
visitor browser session on top-level navigation (`__Host-agentre_share_seen` /
`agentre_share_seen`), not on subresources or failed opens. Management endpoints
(`/v1/app-shares*`) live under `SessionOrDeviceAuth` for both console (session + CSRF) and
desktop (device access token). Route-tree tests live in `internal/api/portforward/share_test.go`.

Endpoints are declared as structs with `mux.Meta`, which carries path and method:

```go
// internal/api/healthz/healthz.go
type HealthzRequest struct {
	mux.Meta `path:"/v1/healthz" method:"GET"`
}
type HealthzResponse struct {
	Status      string `json:"status"`
	DBPing      bool   `json:"db_ping"`
	Redis       bool   `json:"redis"`
	SyncVersion string `json:"sync_version"`
}
```

Controllers stay this thin — no business logic, no direct repository access:

```go
// internal/controller/healthz_ctr/healthz.go
func (h *Healthz) Healthz(ctx context.Context, _ *api.HealthzRequest) (*api.HealthzResponse, error) {
	resp := &api.HealthzResponse{Status: "ok", SyncVersion: syncwire.ContractVersion}
	// ...
	return resp, nil
}
```

## Startup order

`cmd/server/main.go` registers components in an order that matters:

```
component.Core()      → config, logger
trace.Trace           → must be early; later components check trace.Default() before wiring in
metric.Metrics        → registers gin middleware + GET /metrics
component.Database()
component.Redis()
RegisterDefaults      → needs Redis (session store)
cron.Cron()
RunMigrations
task.Task
task.MirrorResident
task.PortForwardResident → before mux, so shutdown stops accepting forward requests before closing the pool
task.UsageRefreshResident → before mux, so no request starts a usage pull after shutdown stopped them
web.MountSPA
mux.HTTP(router)      → collects middleware registered above; must stay after those components
task.RelayDrain       → registered after mux deliberately, so reverse-order shutdown drains relay before mux
```

Registering `trace` or `metric` after `mux.HTTP` means their middleware never attaches
and you get no spans and no metrics, with no error. `task.RelayDrain` is the deliberate
exception: it has no HTTP middleware and must follow `mux.HTTP` for its shutdown ordering.

### Deploy-time config vs runtime settings

`bootstrap.LoadServerConfig` is the only reader of the config file's `server` section, and
that section holds only what the server must know before any request can succeed:
`public_url`, GitHub OAuth, the encryption keys and the optional WebAuthn RP overrides for
local development. Rate limits, credential lifetimes, registration rules, trusted proxies,
the port-forward domain and the release check are runtime settings owned by the admin
console (see [Multi-instance safety](#multi-instance-safety)) and stored in the database.

`ServerConfig` has no field for the moved keys, so mapstructure drops them silently. To keep
that visible instead of mysterious, `LoadServerConfig` also scans the raw `server` section
and logs one warning naming every moved key still present. Startup continues: a leftover key
is dead configuration, not an error.

## Multi-instance safety

The deployment runs multiple replicas by default: `deploy/helm/values.yaml` sets
`autoscaling.enabled: true` with `minReplicas: 2`. "There is only one of me" is never a
safe assumption — it is false from the first install, not just under load.

**Shared vs process-local state.** MySQL and Redis are the only state visible to the
whole fleet. Anything else — a `sync.Mutex`, a package-level cache, cago's in-process
`cron.Cron()` schedule — lives in one replica's memory and is invisible to its siblings.
If something must happen exactly once, or must see what every replica has done, it has to
go through the database or Redis, not process memory.

**Runtime settings across replicas.** Admin-editable runtime settings live in
`server_settings` (one JSON row per section); anything never saved falls back to
`runtimesettings.Defaults()`. After migrations and before HTTP, every replica loads the
stored rows into the in-process `runtimesettings` holder. A save writes the section and its
audit entry in one transaction, then bumps the Redis key `runtime_settings:version` and
publishes on the `runtime_settings` channel; every replica reloads on a message and also
compares the version key every 5 seconds, so a lost message or a Redis reconnect still
converges inside the 10-second budget. A reload failure keeps the current values and
retries on the next tick.

**Model catalogue across replicas.** Each replica caches the merged catalogue for 5 seconds,
measured from the start of the read, and reloads it on the next use after that; the replica
that saved reloads at once. There is no notification to lose and no query while nobody reads,
and every replica sees a save inside the 10-second budget. A failed reload fails the read
instead of pricing with stale data. Admin pages bypass the cache. See
[Model catalogue](#model-catalogue).

**Check-then-write across replicas.** A read followed by a conditional write is not safe
once two replicas can run it concurrently: both can read the same "not yet done" state and
both proceed. Put the condition in the `UPDATE`'s `WHERE` clause instead, and check
`RowsAffected` to learn whether *this* call was the one that changed the row — don't just
check the returned error. See `internal/repository/device_flow_repo/device_flow.go`'s
`MarkConsumed` (`WHERE device_code=? AND consumed_at=0 AND denied_at=0`) and
`Approve`/`Deny`, and `internal/repository/device_token_repo/device_token.go`'s `Revoke`
(`WHERE id=? AND revoked_at=0`): all four return `(int64, error)` so the *service*, not the
repository, decides what a lost race means — `internal/service/device_svc/device.go`'s
`ExchangeToken`, `Refresh`, `Approve` and `Deny` each check `n != 1` and turn a lost race
into the right error for that call. The `WHERE` clause has to spell out *every* state that
makes the write wrong, not just the one the caller was racing: `MarkConsumed` carries
`denied_at=0` as well, because the entity check it backs up (`flow.IsDenied()`) runs before
the transaction and a "deny" committed in that gap would otherwise still hand the device a
token.

A write with no conditional `UPDATE` to hang the decision on needs the database to arbitrate
some other way. `device_repo.Upsert` writes with `INSERT … ON DUPLICATE KEY UPDATE` and then
reads the settled row back inside the same transaction (MySQL has no `RETURNING`), rather
than a find-then-create, so two exchanges for the same device converge on one row instead of
racing to a `uk_devices_user_fingerprint` duplicate-key 500.

**`ON DUPLICATE KEY UPDATE` only arbitrates when the table has exactly one unique key.**
MySQL fires it on whichever unique key the row collided with, and does not tell you which —
`clause.OnConflict{Columns: …}` is decorative in the MySQL dialect. `devices`,
`sync_account_seqs`, `sync_device_states`, `sync_avatars` and `agent_session_saves` each have a
single unique key, so the clause means what it reads like. `sync_objects` has two
(`uk_sync_objects_identity` and `uk_sync_objects_natural`), and there the clause would quietly rewrite *another account
row's* content under its own `sync_id`. `sync_repo.Save`
therefore splits into a version-guarded `UPDATE` plus a plain `INSERT` with no
`ON DUPLICATE KEY UPDATE`, and returns whatever `1062` that `INSERT` raises instead of
swallowing it. A location collision (`uk_sync_objects_natural`) is the R4b backstop. An
identity collision (`uk_sync_objects_identity`) means the stored row's version is not below
this write's, which cannot happen while version allocation and the write share one
transaction — so it signals a broken invariant, and swallowing it would report success for a
row that never landed. Before adding an upsert, count the table's unique keys.

Inside a transaction, put the conditional `UPDATE` **first**, before any write that depends
on winning: `ExchangeToken` marks the flow consumed before it touches `devices`, and
`Refresh` revokes the old token before it inserts the new one. A loser then writes nothing
at all, rather than emitting rows that only the rollback takes back out.

**Adding a scheduled task.** cago's cron (`cron.Cron()`, registered in
`cmd/server/main.go`) is an in-process `robfig/cron` with no leader election — every
replica runs every registered func on its own schedule. Wrap the job so only one replica's
run per period actually executes, following `internal/task/task.go`'s `withPeriodLock`:
`TryLockKey` for the period with a TTL a bit shorter than the cron period, and no matching
`Unlock`. cago's locker `UnlockKey` is an unconditional `DEL` that doesn't check ownership,
so unlocking after the TTL has already rolled over to another replica would delete *that*
replica's lock — TryLock-and-let-expire avoids that. A replica that loses the race returns
`nil`, not an error, so the N-1 non-winning replicas don't log spurious `cron error` noise.

**Reaching the replica that holds a resident connection.** A period lock answers "who runs
this round"; it does not answer "who is holding the connection this request needs". The
session mirror has both: one replica claims a machine under a renewable Redis lease
(`mirror_svc.machineLease`) and keeps the relay connection resident, while the load balancer
sends each save/delete to whichever replica it likes. The replica that takes the request can
only reach its *own* followers, so a change made anywhere else has to be addressed to the
lease holder — `mirror_svc` publishes a JSON hint on a Redis Pub/Sub channel derived from the
lease key (`hint.go`), and the follower consumes it on its resident loop. Do not "fix" this
by letting every replica follow the machine: the lease exists so one conversation is not
mirrored twice. The reconcile cron stays as the backstop, so a lost hint costs latency, not
correctness — but *only* latency-tolerant work may rely on the backstop alone. Deleting is
not one of them: until the holder is told, its live frames write the conversation the account
just deleted straight back in.

**Telling every replica that a machine's connection is gone.** A client channel lives and
dies with one daemon websocket (`relay_svc.Route.ConnID`), and the client may hang off any
replica. When that websocket ends, `relay_ctr` closes every channel attached to it with the
channel error frame `ChannelCodeTargetOffline` followed by the empty payload; both clients
treat that code as transient and reopen with backoff. The mechanism is in
`relay_svc/framebus_gone.go`:

- The connection is declared gone by its own handler's teardown, or by the machine's next
  `RegisterDaemon` when that comes first (a dead replica never tears down, and an abrupt drop
  takes up to the 45-second read timeout to notice). Everything is keyed by `ConnID`, so a
  late teardown cannot touch channels opened on the replacement.
- Presence names one connection. `RenewDaemon` answers offline to any other, on the same replica
  too, so a connection that is no longer named ends itself and the machine registers again.
- Each replica with attached channels is listed in `relay:replicas:<link>` and gets a notice
  on the frame stream it already consumes. A `relay:gone:<link>` tombstone refuses channels
  that attach after the notice, while presence still names the old connection.
- The backstop is the channel's presence renewal (every 5 seconds): it closes the channel when
  the tombstone exists, or when the machine's presence has expired or names another
  connection. A replica that dies for good together with its machine is therefore noticed
  within the 30-second presence TTL plus one renewal.

A `FrameWriter` opts in by implementing `DaemonGoneListener`. The server's own resident
connections do not: `mirror_svc` compares `DaemonConnID` itself.

**Live frames are not mirrored.** Preview frames, session hints and the message queue
(the full list of queued and undelivered messages) carry no `seq`;
`mirror_svc` recognises them and drops them without storing or logging their contents. The
console reads the queue straight from the relay: `relayClient.ts` delivers it through
`onMessageQueue`, converted to the shared package's snapshot shape, and keeps the newest one
per conversation so that a view mounted after `session.attach` still gets it. When a later
handshake reports a different `host_run_id`, the queues held for the old process are
replaced by empty ones.

**Startup one-shot work.** Work that must run exactly once across a concurrently-starting
fleet — migrations are the current example — needs a distributed lock, not just an
in-process guard. `migrations/migrations.go`'s `RunMigrations` takes a MySQL named
lock (`withMigrationLock`) on a connection obtained via `sqlDB.Conn(ctx)` before running
gormigrate, because named locks are session-scoped and a `*gorm.DB` call can otherwise
land on a different pooled connection than the one that acquired the lock. It polls
`GET_LOCK(name, 0)` — the zero-timeout form, which returns immediately — rather than letting
`GET_LOCK(name, <timeout>)` block, up to a 120s budget, so a replica that can't get the lock
fails loudly instead of hanging past its startup probe. `GET_LOCK` has three outcomes, not
two: `1` acquired, `0` held by someone else, and `NULL` when an error occurred; only `1`
counts as acquired, and the other two keep polling until the budget runs out.

## Activity statistics

The console's Overview is statistics-first, and its numbers come from a channel that is
**separate from the session mirror and off by default**.

**Why a second channel exists.** The mirror's scope is the account's *saved* conversations
(`agent_session_saves`), so anything a user never saved has no server-side trace at all.
Counting only what the mirror holds would understate every account without saying so. The
activity channel closes that gap by carrying counts only.

**What travels.** `agentre/internal/pkg/activityrollup` buckets a machine's sessions into
`(day × agent × backend × provider × model × project) → count`. Its `Activity` struct has
no field for a title, a path or a cwd, so conversation content cannot flow through this
channel — the boundary is structural, not procedural. `agent_activity_daily` mirrors that
shape: the columns that would hold content simply do not exist.

**A day is the day a conversation was *created*.** That choice is what makes the channel
converge. Bucketing by last activity moves a session from day to day as it is continued,
while the incremental lower bound advances past the days it left behind — one conversation
worked on for thirty days would be stored as thirty separate counts of one, and a one-shot
backfill would see only its last day, so backfill and incremental polling would produce two
histories that disagree. A creation day never moves, so a day's count is final once
written. The cost, stated plainly: the heatmap reads "conversations started that day", not
"conversations active that day", and a week-long conversation lights only its first cell.

A pull therefore **replaces** rather than merges: `DailyRepo.ReplaceBucketsFrom` deletes
`[since_day, ∞)` for that machine and writes the answer in one transaction. Merging is
only correct while the dimension combo is unchanged — a session that switches model
between rounds writes a new bucket and leaves the old one behind, and counts have nothing
to be checked against, so the day just silently gets bigger.

The `scope: "saved"` fallback still buckets by last activity: the mirrored row's
`createtime` is when *this server* first learned of the conversation, so one catch-up would
stamp a batch of old conversations with today and collapse the whole heatmap into one cell.
That path recomputes from the full list on every read rather than accumulating, so a moving
day costs it nothing.

**Direction.** The server pulls. `mirror_svc` dials out through the relay and calls
`RPC_METHOD_ACTIVITY_ROLLUP`; both peer kinds — the desktop app and `agentred` — register
the same method, so one implementation serves both. The rollup client is a one-method
interface (`mirror_svc.ActivityRollupClient`, consumed as `activity_svc.ActivityPeer`) and
is deliberately **not** part of `RelaySession`: the mirror's replies carry transcripts,
these carry counts, and the two must not become reachable from the same handle.

**The switch and the floor.** `user_settings.activity_stats_enabled` defaults to 0. While
it is off, `activity_svc.Pull` returns before sending a byte — asking a machine what it did
today *is* the reporting, whether or not the answer gets stored. Turning it on also writes
`activity_settings.activity_backfill_from`, the pull's lower-bound day: empty means "no
floor" (the opt-in dialog's *backfill history* checkbox), otherwise the day it was enabled.
Backfill is a stored floor rather than a one-off catch-up run precisely because a machine
that is offline at that moment would otherwise be skipped forever; the periodic pull
converges instead. Turning the switch off deletes the account's counts in the same
transaction that flips it, which is what the confirmation dialog promises.

**Day boundaries** are `char(10)` `"2006-01-02"` strings cut in the **server machine's**
timezone, end to end: the rollup request, the stored column, the heatmap cell key and the
next `since_day` are the same literal. One account's machines can sit in different
timezones, and a single day boundary is the only way its activity does not get split across
two cells.

**Two scopes, one shape.** `activity_svc.Overview` returns `OverviewView` either way:
`scope: "full"` reads the rollups, `scope: "saved"` aggregates the saved conversations in
Go when the switch is off. The frontend branches only on `scope` to decide whether to show
the narrower-coverage notice — it does not render two different pages.

**Multi-instance.** `crontab.PullActivityRollups` runs every 10 minutes under
`withPeriodLock`, so one replica per period walks the opted-in accounts, skips machines
that are offline or revoked, and dials the rest through a short-lived connection
(`mirror_svc.Supervisor.WithMachine` — no lease, nothing resident). One machine's failure
does not end the round; see [Multi-instance safety](#multi-instance-safety).

**What the console gets that the service does not compute.** `activity_svc.Overview`
deliberately omits `devices_online` / `devices_total` — device presence is the device
domain's fact, and `stats_ctr` joins it in. Per-machine backfill *progress* is not
reported at all: `ReportedThrough` answers "reported through which day", which cannot be
turned into "how many days remain" when the floor is "no floor". The frontend treats that
field as optional and simply omits the line.

## Token usage and bills

Token usage shares the switch, the floor and the pull direction of
[Activity statistics](#activity-statistics) but is stored apart (`agent_token_daily`, one row
per day × machine × dimension combo, and `agent_token_cursors`), because its day is the day the
usage happened. `activity_svc` collects it; `usage_svc` reads it.

**Pull.** The increment is `agent_token_cursors.record_cursor`: the machine answers whole days from
the first one that got a new record, or "unchanged". New records are all it looks at: records
that were already booked and then reassigned (merged projects, say) do not count. The last
stored day is therefore always taken again: when the answer does not reach back to it,
`activity_svc.PullTokens` asks once more from that day without a cursor, and writes only if the
rows differ. Earlier days are never revisited. Session counts get the same effect from
`since_day`. Both pulls discard their answer when the switch was turned off, or off and on
again, while the machine was answering (`sameOptIn`). They store at `READ COMMITTED`
(`storeAnswer`): replacing days is a delete followed by inserts, and under `REPEATABLE READ` the
gap locks of that delete deadlock accounts that store at the same time.

**Reads.** `usage_svc.Overview` and `Bill` answer the shapes in `syncwire/usage.go`, which owns
ordering, folding and rounding; name normalisation, price selection and amounts come from
`usagekit`. Amounts are computed on every read and never stored. SQL does the grouping
(`TokenDailyRepo.SumByDims`), and all queries of one answer run in one read-only
`REPEATABLE READ` transaction: a pull that commits between them would otherwise make the
rankings add up to different totals. `sumByDims` refuses a grand total beyond `int64`, so no
later sum can wrap. `syncwiretest.UsageCase` pins both answers byte for byte; the desktop runs
the same case.

**Refresh on view.** A read answers from stored numbers and calls
`activity_svc.Refresher().Trigger`, which returns at once. The background round claims
`activity:usage_refresh:<user_id>` in Redis with `SET NX` and a one-minute TTL, so all replicas
together make at most one round per account per minute; a claim that is only a few seconds early
waits for the key to expire, because a page polls once a minute. A round pulls token usage only,
has its own 50-second budget, and shares `activity_svc.MachinePuller` with the scheduled round.
The two may pull one machine at the same time: each answer replaces whole days together with
its cursor in one transaction, so the last one to commit wins and the next pull resumes from
the cursor stored with it.

**Notification.** A refresh or scheduled round that replaced any machine's usage publishes
`usage_updated` on the account channel (`Notification.account_usage_updated`, no payload), and
open consoles and desktops read again. Rounds that changed nothing stay silent.

## Model catalogue

`model_catalog_svc` owns the table of official prices and context lengths, one entry per full
model name or series. It merges two sources and never re-implements a rule: name
normalisation, series matching, price selection and validation all come from
`github.com/agentre-hub/agentre/pkg/usagekit`.

- **Built-in data** is `usagekit/builtin.Entries()`, compiled into the binary and never stored.
- **Admin adjustments** live in `model_catalog_adjustments`, one row per normalised name
  (`uk_model_catalog_adjustments_name`). `prices` (the whole dated price list as JSON) and
  `context_length` are judged separately: `NULL` means untouched, so that half follows the
  built-in data of the running version; any other value, including `[]` and `0`, replaces it.

Consumers:

- `ModelCatalog().Current(ctx)` returns the merged `usagekit.Catalog` for pricing and context
  lookups. It is shared and read-only; set `Custom` on your own copy of the struct.
- `GET /v1/model-catalog?revision=` serves `syncwire.ModelCatalog`. `revision` is a digest of
  the served content, so it is the same on every replica. Vendor, source and checked date are
  not served, and neither is an entry with no price and no context length: clients reject the
  whole answer over one empty entry.
- `/v1/admin/models*` (contracts in `internal/api/admin/models.go`) serves the admin page. The
  list answers a full model name with the series that cover it and the entry that supplies each
  value; `name-preview` lists the models a new series covers.

Every admin write takes the `version` the entry was read with. A create is arbitrated by the
unique key, an update or delete by `WHERE id=? AND version=?`; the loser gets 409
`AdminModelConflict`. The row and its audit entry share one transaction. `dry_run: true` runs
the same validation and returns `recalculate_from` (the first day whose old bills change, empty
when none do), `recalculates_earlier` and `affected_models` without writing, which is what the
confirmation dialogs use. `recalculates_earlier` is set when the entry's earliest price changes:
`usagekit` prices days before any effective date by that price, so they change too.
"Today" is `activitystats.ServerZone()`, the same day boundary usage is stored by.

## Custom model prices

An account's own unit prices are synced data, not a table: one `sync_objects` row of
`kind=model_price` per (provider, model name or series). Payload shape and the natural key
(`syncwire.ModelPriceKey`) come from `syncwire`; validation and matching come from `usagekit`,
applied once in `sync_entity` (`NewModelPrice`, `ParseModelPrice`, `ModelPriceKey`).

- **Device push.** `sync_svc` derives `scope_sync_id` from the payload and clears the
  fingerprint, so a client-supplied key is never used. An invalid price is rejected for that
  item alone. The kind is in `live_natural_key`: the last write on a key wins and the other
  row is tombstoned. Clearing a price is an ordinary tombstone, which a stale write on the
  same `sync_id` cannot revive.
- **Console.** `model_price_svc` writes through `orgwrite`. `/v1/model-prices` (browser
  session only, CSRF on writes; contracts in `internal/api/modelprice`) serves the price
  view with matching and price selection already resolved, a series preview, save and clear.
  A refused save answers 400 `ModelPriceInvalid` with `data.errors[].field` naming the request
  key.
- **Consumers** take `ModelPrice().CustomPrices(ctx, userID)` and set it as
  `usagekit.Catalog.Custom` on their own copy of the catalogue.

Deleting a provider or turning activity statistics off leaves the prices; deleting the
account removes them with the rest of its sync data.

## Session relations

### Session–issue links

A link between a saved session and a board issue is a `sync_objects` row of
`kind=session_issue_link`; the payload and natural key (`syncwire.SessionIssueLinkKey`) come
from `syncwire`. It never changes the issue's stage.

- **One row per pair.** The kind is in `live_natural_key`. `sync_svc` derives `scope_sync_id`
  from the payload and rejects an item whose key cannot be derived. On a device push the last
  write wins and the other row is tombstoned at a lower version; the console returns the
  existing link instead of writing a second one.
- **Links go with what they point at.** `orgwrite.TombstoneLinksOfSession` and
  `TombstoneLinksOfIssues` run in the transaction that removes the saved session
  (`saved_session_svc`) or the issue (`issue_svc`, and `sync_svc` for a device's deletion).
- **Console.** `issue_svc.SessionLinks()` serves `/v1/workspace/session-issues` (list,
  candidates, link, create, delete). Only sessions saved to the account have links: reads of
  any other session are empty, writes answer 404. The check runs under the account sequence
  lock, so a link cannot land after its session was deleted.

### Dispatch records and shared directories

`kind=session_dispatch` records that one session handed work to another. Only desktops write
it; the console reads.

- It has no natural key: a record is updated by its `sync_id`. An empty conversation id means
  that end is not saved to the account and is stored as is; the desktop fills it in later on
  the same `sync_id`. `syncwire.GuardPayload` refuses any extra key, so task text never arrives.
- `orgwrite.TombstoneDispatchesOfSession` removes every record naming a session, at either end,
  in the transaction that removes the saved session.
- `GET /v1/workspace/session-relations` (`agent_session_svc.Relations()`) answers both
  directions plus the sessions sharing the code: same machine, same mirrored `cwd`, running by
  the index's own predicate. An end the account does not hold has neither `conversation_id` nor
  `title`. The directory is only compared. A session without one gets an empty list, the same
  answer as when nothing else is running.

## Engine profiles, devices and dispatch

"Who a member is", "what runs it" and "where it runs" are separate. The server keeps the account-level half of that model in
`sync_objects`, so desktops receive it through `/v1/sync/*` like any other kind; the console
reads and writes it through its own browser-session routes. There is no per-device engine
object: that kind is not in the pinned `pkg/syncwire`, so a push of one is rejected like any
unknown kind, and no route creates or edits one.

The contract marks some payload keys as required (`syncwire.RequirePayloadFields`): a missing
key is damaged data, never a default, and "none" is written as an explicit empty value. A
pushed item without one is rejected on its own and the rest of the batch continues; a
tombstone carries no payload, so it is not checked. Rows the server creates itself get the
explicit defaults from `orgwrite.NewPayload` (`engine_svc.newProviderDoc` for providers).
That includes an `automation` row's switches, timezone and two device fingerprints, so
server-created automations satisfy the same required keys as pushed ones. Add a default
there whenever the contract gains a required key for a kind this server creates.

**Engine profiles** (kind `engine_profile`; `/v1/engine/profiles*`, `engine_svc`). One
profile is the account default; it cannot be deleted until another one is made the default
(`PUT /v1/engine/profiles/:sync_id/account-default`). Deleting a profile clears the members'
and departments' references to it in the same transaction, so they follow the next level up
(member › department chain › account default); `GET …/references` lists who would be
affected. A member's execution settings (`engine` on the org agent: profile reference,
"where it runs" constraint, skill grants) and a department's
`default_engine_profile_sync_id` are written through the org write endpoints.
CLI paths are per `(runtime, device)` (kind `device_cli_path`,
`GET`/`PUT /v1/engine/device-cli-paths`; an empty path means auto-detect).

**Device prefs** (kind `device_pref`, keyed by device fingerprint, payload
`{labels, sort_order}`; `GET /v1/engine/device-prefs`, `PUT …/order`, `PUT …/labels`). Only
live `desktop` and `agentred` devices take part; `cli` and `web` devices never appear.
The list is the account device order, built by the shared `dispatch.OrderDevices`: devices
with a pref by `sort_order`, ties by fingerprint, and the rest after them by fingerprint.
The console has no "this computer" and no local-first switch, so its order is exactly the
account order.

**Device facts** (table `device_facts`, one row per device). A desktop or agentred reports
what it can run with `POST /v1/devices/facts` using its own access token (4 MiB body cap,
validated values and lengths, the whole report replaces the previous one and the server records when it
arrived). `GET /v1/devices/facts` and `GET /v1/devices/:id/facts` return the last report even
while the device is offline. Revoking a device deletes its facts.

**Device plugin write-back** (`POST /v1/devices/self/plugins/:sync_id/tool-allow` and
`POST /v1/devices/self/plugins/:sync_id/people`, `device_svc.PluginWrites`). Uses the same
device credential and `SyncVersion` gate as `POST /v1/devices/facts` (refusing personal tokens,
`cli` and non-session devices). `tool-allow` idempotently sets `tool_modes[tool] = "allow"` on an
enabled plugin (404 when missing, deleted, or disabled); `people` idempotently appends or updates
`link.people` only when the plugin is pinned to the calling device (403 otherwise). Both perform
an `orgwrite.WithTx` locked read-modify-write on the raw JSON object (retrying on `uk_sync_objects_identity`
conflict or deadlock so concurrent updates preserve other fields), emit a normal `KindPlugin`
revision without returning the plugin definition, and broadcast `sync_version` after commit so
desktops sync and account `agentred` instances refresh `GET /v1/engine/snapshot` (whose
`SnapshotMember` entries also carry each member's display `name`).

**Dispatch.** The effective profile is resolved only by the shared
`dispatch.AccountEngines.Resolve` from one per-account lookup built in
`sync_entity.BuildAccountEngines` (member › department chain › account default, where the
account default is still chosen by `sync_entity.AccountDefaultEngineProfile`). The console
reads the result and its `engine_source` from the org response instead of walking the chain
itself. `workspace_svc.WebDispatchPlan` feeds the shared, zero-dependency
`pkg/syncwire/dispatch` `Evaluate` — the same function the desktop and agrctl run — with that
profile (or a per-session override), its constraint, the device prefs, the stored facts,
presence, every provider the profile uses (main and model routes), project paths and the
project's default device. `GET /v1/workspace/org` also returns the effective profile (with its
source) and, for members and departments, `inherited_engine`: what "follow" would resolve to.
`GET /v1/workspace/dispatch-target` returns the plan: the engine, every device with its
verdict and reason code, the chosen device and how it was chosen. The console sends the
chosen device the engine profile itself (`RuntimeRunRequest.engine_profile` and
`engine_profile_sync_id`); the server builds no run request. `GET
/v1/workspace/engine-profile-availability` is the same evaluation for one profile with no
member constraint and no project, for the settings page's "on each device" section.

**Provider keys.** `llm_provider` payloads store the API key encrypted (AES-256-GCM, value
`enc:v1:<key id>:<base64>`, bound to the account and the provider `sync_id`) with the
server's master encryption key (`server.encryption_key`), which never enters the database.
Each purpose derives its own 32-byte subkey from the master with HKDF-SHA256 (`info =
"agentre-server/" + purpose`); provider API keys are the `provider-api-key` purpose, so
ciphertext sealed for one purpose cannot be opened under another. The key id is a truncated
HMAC of a fixed label under the master key, so it identifies the master key without
revealing it and is the same for every purpose. `server.encryption_old_keys` (one
comma-separated string) only decrypts.
Sync pulls give the plaintext only to desktops; other devices get the payload without
`api_key`. An empty value means "no key"; any other stored value that is not ciphertext is
damaged data, so pulls, leases and console reads fail with `providerkey.ErrUnopenable`
instead of using it. The engine snapshot carries provider metadata and "who can reach"
(`reach`) but never a key. The console reads and writes `reach` on the provider (`mode`
`any` or `devices`; listed devices must be the account's live desktops or agentreds).

**Key check at startup.** `bootstrap.EnsureEncryptionKeys` runs once per start, after the
migrations and `engine_svc.InstallMasterKey`, and before the scheduled tasks and the HTTP
server (`cmd/server/startup_order_test.go` pins the order). It coordinates both ciphertext
domains without either service importing the other's repository — `engine_svc` owns
`llm_provider` (`CheckProviderKeys` / `ResealProviderKeys`) and `automation_svc` owns
`automation_webhooks` (`CheckWebhookKeys` / `ResealWebhookKeys`):

1. Read-only scan across both domains first, page by page by primary key across all
   accounts (tombstoned providers and orphaned webhooks included). Any ciphertext whose key
   is not configured fails startup before anything is written. Damaged values are left
   unchanged and logged by account and sync id only.
2. When old keys are configured, each domain re-encrypts its old-key rows with the current
   key:
   - `llm_provider`: one transaction per row, in the usual lock order (the account sequence,
     then the row with `FindForUpdate`), working from the locked row and updating only
     `payload` (`SyncObjectRepo.ReplacePayload` — no new version, no timestamp, no
     broadcast). The row lock is required because MySQL normalizes JSON so comparing the
     old `payload` text in `WHERE` does not work.
   - `automation_webhooks`: per-column compare-and-set on the old ciphertext
     (`WebhookRepo.ResealToken` / `ResealSecret`, matching `id` and the old sealed value),
     leaving `token_digest` and `updatetime` untouched and keeping an empty secret empty.
     A concurrent `Rotate`, `SetSecret` or another replica's re-seal wins cleanly without
     being overwritten.
3. Each re-sealed domain scans again and warns on any row still using an old key; the
   combined "old encryption keys are no longer used and can be removed" line is logged only
   when neither providers nor webhooks still use an old key.

Every step can be repeated, so replicas may start together and an interrupted run continues
on the next start. Operator steps: [deploy/README.md](../deploy/README.md#更换加密密钥).

**Leases.** An agentred gets a key only through `POST /v1/engine/leases`: same account, not
revoked, valid for `engine_svc.LeaseTTL` (30 minutes), re-checked on every renewal. Existence,
enabled and reach come from one shared `dispatch.CheckProvider` call — the same rule dispatch
uses — so a turn lease is refused exactly when dispatch refuses the device because of the
provider: disabled before unreachable, and an empty or unknown `reach` mode reaches no device.
`test` and `discover` may still lease a disabled provider (they are how it gets enabled).
Removing a device, deleting a provider, changing its key or endpoint, or narrowing its reach
(`engine_svc.ProviderLeaseRevocation` decides which devices lose it; the same rule runs for
console writes and desktop pushes) publishes a `lease_revoked` frame on the account channel
after the write commits. `accountchan_ctr` turns it into
`Notification.account_lease_revoked{provider_keys}` and delivers it only on the daemon
connections whose fingerprint the frame names (all daemons when it names none); client
connections never receive it.

An online agentred drops the named keys as soon as it receives the frame. An offline one
cannot be reached, so it may keep using them until its lease expires — at most 30 minutes.
A key already handed to agentred cannot be recalled remotely; if it is suspected of leaking,
replace it at the provider.

The lease endpoint is rate limited per authenticated device
(`server.rate_limit.engine_lease_per_device_per_min`, default 60 per minute, a Redis
sliding window shared by all replicas). The key is the device id, never the IP, account or
request data, so changing the token, provider or purpose does not reset it and two devices
behind one IP do not share it. Over the limit the endpoint answers `429` with `Retry-After`
and issues no key, and the refused request never reads its body or calls the lease service.
With Redis unavailable the limiter fails open, like every other limit in this server. Every
response from this endpoint — including 400, 401, 403, 429 and a recovered 500 — carries
`Cache-Control: no-store`.

## Plugins with an interface

A plugin may declare an interface (`manifest.ui`): web files the desktop and the console run
in a sandboxed frame to draw a tag or a code block in a conversation. The server owns the
source, version, manifest and enabled state of such a plugin and stores its interface files,
so the console needs no device to show it. It never runs plugin code, never proxies network requests for a plugin and never
interprets what a plugin draws. Plugins without an interface keep the ordinary sync path.

**Endpoints** (`plugin_ui_ctr`, `plugin_ui_svc`; request, response and path constants are
owned by `pkg/syncwire/plugin_ui.go`). Auth and the version header are in
[Routing and auth shapes](#routing-and-auth-shapes).

| Endpoint | Behaviour |
| --- | --- |
| `POST /v1/plugins/preview` | Fetches the source, checks it and answers what the user has to confirm, including which content it would take over and from whom. Writes nothing |
| `POST /v1/plugins/install` | Installs or updates. The request carries the commit or archive hash and the file hashes from the preview; the server fetches again and answers `CodePluginPreviewStale` when anything differs. Files are stored first, then the plugin row is written and broadcast |
| `POST /v1/plugins/enable` | Enables an installed plugin, or gives an enabled one back the content another plugin shows. Writes nothing when it is enabled and already shows everything it claims. Disabling and uninstalling need no confirmation and stay on the workspace and sync routes |
| `GET /v1/plugins/ui` | The account's enabled interfaces with the claims each one shows right now, file hashes and non-secret configuration; one that shows nothing is left out |
| `GET /v1/plugins/files/:sha256` | One interface file of this account by content hash; bytes are re-hashed before they are sent. The response is a download with `nosniff` and `Content-Security-Policy: sandbox`, so opening the address never runs it on the console's origin, and it is cacheable for a year |

**Who shows what.** Each claimed tag or language is shown by one enabled plugin: the one the
user installed or enabled last (`claimed_at`), ties going to the lower sync ID. The rule is
`syncwire.ResolvePluginUIOwners`, shared with the desktop and agentred. The browser never applies it:
`GET /v1/workspace/plugins` answers with `ui_owners`, and what an update would take over comes from the
preview, so the plugin page asks for a second confirmation when that was not on screen yet. Installing or enabling
a plugin never changes another one, so disabling or uninstalling it gives the content back.
`claimed_at` is taken in the transaction that writes the row, after the account sequence lock,
and is always later than every existing one, so two replicas cannot tie. An install from the
login merge carries the time recorded on the device, capped at the server's clock; an update
never changes it, so a claim added by a new version stays with a plugin chosen later. Whether
a file can be read or is kept depends on the plugin being in the account, not on what it shows.

A push or a workspace update cannot bypass the plugin endpoints: `plugin_ui_svc/uiplugin` is
the single rule for the fields a client may change (disable, grants, tool modes,
configuration, placement and link; a push may also move `claimed_at` forward, up to the
server's clock), and `sync_svc` returns the merged row to a desktop that pushed something else.

**Fetching.** `internal/pkg/safefetch` accepts only HTTPS addresses without credentials,
resolves the host again for every connection and redirect, refuses the lookup when any
address is not public, and connects to the address it checked. git runs through a loopback
proxy that applies the same dialer. There is no setting that relaxes this. Limits: 100 MB
compressed (git transfer included), 500 MB and 20,000 entries extracted, two minutes for the
whole operation including queueing, four fetches per replica. Working files go to the
process's temporary directory and are removed when the request ends.

**Account lock.** Preview, install, preinstall and file reclaiming take the Redis lock
`plugin:source_lock:<userId>`, so one account runs one at a time across replicas. It lives for
two minutes plus a 30-second grace and is released by its owner only; a replica that dies
leaves it to expire.

**Proxies in front of the server.** A preview or install answers only when it is finished,
which can take about 150 seconds (the two-minute limit plus cleanup), with no bytes sent
before that. Every reverse proxy, gateway or CDN in front must wait at least that long for the
response; the console itself waits 180 seconds. The Helm chart's HTTPRoute sets no timeout.

**Storage and reclaiming.** Files live on the shared data volume at
`<data>/plugin-ui/<account>/<hash[:2]>/<hash>`, next to the hosted git directory, and are
written to `<data>/plugin-ui/.tmp` first and renamed. `plugin_ui_files` holds one row per
account and hash (size and when it was last referenced); an account may keep 200 MB, counting
each hash once. `reclaim_plugin_ui_files` runs hourly: it refreshes every file referenced by
an installed plugin, disabled ones included, then deletes rows and files unreferenced for 24
hours, re-checking each under the account lock. Deleting an account deletes its rows in the
purge transaction and its directory after it.

**Bundled plugins.** The plugins shipped with the product are embedded in
`pkg/pluginspec/bundled`, so preinstalling needs no network. `EnsureBundled` creates each once
per account and records it in `plugin_preinstalls`; the record outlives the plugin and its
tombstone, so a disabled or uninstalled one is never brought back. A bundled plugin is
added enabled with `claimed_at` 0, so it never takes content from a plugin the user chose; one
whose key exists is not added.
`user_svc` calls it after creating an account and never fails the login over it;
`preinstall_bundled_plugins` runs two seconds after start and every five minutes for accounts
that are still missing one.

**Market sources.** `GET /v1/market/official` serves the official catalog that
`pull_official_market_catalog` caches in Redis every 30 minutes. `GET /v1/market/sources/:sync_id`
reads one of the account's own `plugin_source` rows: the client sends the sync id, never an
address. `market_svc` fetches its index through `plugin_ui_svc` with the rules above, a
30-second limit and the same four slots, caches a success for ten minutes (`?refresh=true`
skips the cache) and answers a stable reason (`unreachable`, `refused`, `invalid_index`,
`too_large`) with HTTP 200. The console then asks an online device to read a source the server
cannot reach.

## Automation run records

An automation's **definition** lives in `sync_objects` (kind `automation`, whole-row
last-write-wins, `syncwire.AutomationPayload`); its **run records** live in
`automation_runs`, a separate append-only log keyed `(user_id, run_uid)`. They are not in
the payload for the reason the payload cannot express them: the row is replaced wholesale
by whichever device pushes last, so a batch of runs kept in it would be overwritten by the
next sync. `automation_runs` is not a sync object: no version, no tombstone, no merge. The
server never runs an automation, opens a session or executes a script — it stores the
definition, accepts the reports and answers reads.

**Who may report.** Any usable desktop of the account may report a run of a live
automation of that account. The execution device is *not* a gate: any desktop can change
it, so refusing the others protects nothing — and a 403 is what the desktop reporter reads
as a login problem, which stops the whole round and retries that one record forever. The
only row that is not overwritten is a `run_uid` already stored for **another** device
(`automation_runs.device_fingerprint`): that one is answered in `AutomationRunsResult.gone`
and the response stays a 200. A run whose automation is missing, tombstoned or undecodable
is answered in `gone` as well: that list is how the reporter learns to stop resending it. A
malformed run is a 4xx naming **only** its `run_uid` (`automation_svc.RejectedError`); the
reporter splits a 4xx batch into single runs and skips exactly that one, so the message may
not echo a status, reason or prompt. `gone` therefore means "stop reporting this uid", not
"this automation is gone" — the two causes share the list because the reporter's action is
the same.

**Idempotence and the revision guard.** `revision` is monotonic per `run_uid`, and "newer
wins" is the `UPDATE`'s `WHERE … AND revision<?` — not a read followed by a write, which
two replicas would both pass. When that update changes nothing, the repository
distinguishes "no such row" (plain `INSERT`) from "a newer or equal revision is already
stored" (no-op); an `INSERT` that loses a first-report race to its sibling is retried
through the same guard. It does not use `ON DUPLICATE KEY UPDATE`: the table has exactly
one unique key (so the clause would arbitrate correctly) but the per-column conditional
rewrite it needs is either a wall of `IF()`s or the deprecated `VALUES()`.

**Retention.** After a report the automation is trimmed to
`syncwire.AutomationRunsKeptPerAutomation` (200) rows, newest by `(fired_at, id)`.
Unfinished runs (`queued` / `running` / `waiting`) are never trimmed: a run can sit in
*waiting for you* overnight, and dropping it would remove the session from the list. The
list endpoints read at most 200 rows anyway (default 50), so the few extra unfinished rows
cost nothing.

**Reads.** `GET /v1/automations/runs` resolves the automation object first and answers
**404** when it is gone — "deleting an automation makes its runs unreadable" is a read
rule, the rows stay in the table. `GET /v1/automations/last-runs` is one query (a
`ROW_NUMBER() OVER (PARTITION BY automation_sync_id …)` window over
`idx_automation_runs_automation`) plus one object lookup for liveness, never one query per
automation.

**Columns.** `prompt` and `reason` are `mediumtext`, not `text`: the shared contract allows
256 KiB each and `text` stops at 64 KiB. Longer text is truncated on write with
`syncwire.TruncateAutomationReportText` instead of being rejected — a client that forgot to
truncate should not cost the user the whole record. `run_status` / `trigger_source` are
`utf8mb4_0900_bin` enum-ish literals from the cross-end vocabulary
(`automation_entity`); `trigger_source` is not called `trigger` because `TRIGGER` is a
reserved word, and the run status is not called `status` because `status` already means
the soft-delete flag in this repository.

## Automation definitions on the console and agrctl

Both hosts write the same `sync_objects` row through `automation_svc.Definitions()`:
the web console via `POST /v1/workspace/automations{,/update,/delete,/toggle}` and agrctl's
account executor via the `automation` kind of `POST /v1/ctl/resources`. Validation lives in
that one service — name required and unique in the account, agent required and live, prompt
required, a 5-field cron plus a known timezone when the schedule is on, an interpreter from
the shared allowlist, and an execution device that is an active `desktop` of the account.
A created automation is disabled until it is enabled, like the desktop's own create.
Reference checks follow the issue board's rule: the agent, session device, execution device,
project, engine profile, provider and model are verified only when **this request mentions**
their key, so a stale reference never blocks a rename, a prompt fix or a toggle. Each refusal
has its own `31504`–`31521` code and localized text; no message contains a sync id or a
fingerprint, and the secret-value refusal names only the env key.

Updates are read-merge-write inside one `orgwrite.WithTx` transaction with the row locked
(`FindForUpdate`); each caller sends only the fields it mentions, so a console edit and an
agrctl edit of different fields of the same automation both survive. Deletes are
tombstones, so webhook rows and run history stay where they are; the read paths already
treat a tombstoned definition as gone.

**Secrets never reach this server.** `source_env` rows are `{key, secret}` only: a request
that carries a non-empty value for a `secret: true` row is refused with 422 before anything
is written, and the message names the execution device (Agentre desktop) as the place to set
it. Read paths blank the value even if a damaged payload still contains one. The ctl layer
also refuses `webhookEnabled` with `ctldoc.WebhookManagedNote`; the console writes the switch
through `POST /v1/workspace/automations{,/update}` (`webhook_enabled`, pointer semantics like
the other switches), while the address and signing secret are managed by the Webhook endpoints. Device fields are resolved by the shared
`pkg/wire/ctldoc` rules before the write gateway: the account has no `local` machine, so
`local` as an execution device is a usage error (422) telling the caller to name a desktop.

`POST /v1/ctl/automation-run` is agrctl account mode's only door: it takes the same camelCase
JSON as the desktop's `/ctl/v1/automation-run`, requires `resources:write` for personal
tokens, refuses `dryRun` (it can only run on the execution device) and writes a `remote`
inbox event through `automation_svc.Inbox().Enqueue`. Its success outcome is `sent`, with
the execution device's name and online state; an unknown automation is 404, an automation
without an execution device is 422, a full inbox is 429.

**The console page.** `/automations` is the fifth sidebar entry, right after Reviews and with
the desktop's bolt icon (`components/console/navDestinations.ts`). The page itself is the shared `AutomationPage` /
`AutomationEditor` pinned from `@agentre-hub/agentre-ui`; this repository owns only the
adapter: `frontend/src/pages/automations/useAutomationsPage.ts` (state and fetching) over
`frontend/src/lib/automations.ts` (wire shapes, the HTTP calls, and the wire ↔ draft
mapping). Reads are the two workspace endpoints plus `/v1/automations/runs`,
`/v1/automations/last-runs` and the three Webhook endpoints; writes are create, update,
toggle and delete. The project / Agent / engine-profile / device / model pills are the issue
board's own host implementations (`pages/issues/*Pill.tsx`), fed with this page's
`SyncIdRegistry`.

Writes send **only the keys the user changed** since the draft was loaded (the pointer
semantics above), so an untouched stale reference never blocks a save and a concurrent edit
of another field on the same automation survives. The comparison is against the snapshot
the draft started from, which is set together with the draft and never moves while the draft
is dirty: a background refresh that brings somebody else's change must not make that field
look like a local edit and write the old value back. A web create sends `enabled: true` (the
server's default for a missing key is disabled, the desktop creates enabled ones). A refusal is mapped from its `31504`–`31521`
code onto the editor field it belongs to, carrying the server's localized message; a code
without a field (session device, project, engine profile, provider, model) and any
unrecognized failure land in the form-level notice instead of being swallowed.

Three behaviours differ from the desktop on purpose. Dry run is disabled with the reason
"only on the execution device", because the server neither runs scripts nor opens sessions.
"Run now" enqueues a `remote` inbox event and reports "sent to <device>" or, when the
execution device is offline, that it runs within 24 hours; a full inbox (`31500`) is its own
readable notice. Run records are an append-only log, not synced objects, and the server sends
no account-channel signal when one is reported — so after handing a run to an **online**
device the page watches the run log every poll interval until a record newer than the request
appears (then the unfinished-run polling takes over) or two minutes pass. An offline device
starts no watch. Secret environment variables show only key and secret flag — the value
never leaves the execution device, so the console cannot read or write it. The Webhook
address exists only while the **saved** definition has the switch on: a draft that just
turned it on shows the shared "save first" state, and after saving `POST
/v1/automations/webhook` returns `{url, has_secret}` (`31501` = this deployment cannot issue
addresses). That URL is a credential: it never reaches a log, a persisted query cache or the
page URL.

Runs come from `GET /v1/automations/runs`; "open session" navigates to
`/chat/:conversationId` and leaves every unavailable case (device offline, removed device,
unknown conversation) to the chat page. The list is refreshed on the account channel's sync
signal (and the run log plus last-runs when the tab returns to the foreground) and the run log
is polled **only while a run is unfinished**; a background refresh never overwrites a dirty
draft, drops a run log already on screen, or applies a response that arrived after the
selection changed. Leaving the page with unsaved edits (another nav
item, reload, close) asks first, as does switching to another automation. At narrow widths
one column at a time: the list, then the detail (a selected automation **or** a new draft,
same flag for the title, back control and layout) with a back control — the shared package
has no narrow variant, so the host hides the other column. The execution-device candidates
come from `/v1/devices`: a failed read keeps the last known list (null before the first
success) and is retried on the next presence signal or the next time the editor opens, and
the host says either "couldn't load, retrying" or, when the account really has no desktop,
why nothing can be chosen. A create whose write succeeded but whose read-back failed is not
a failed save: the page leaves create mode with the returned sync id, keeps the draft, and
says so if the list cannot be refreshed either. `frontend/src/__tests__/automations-*.test.*`
pin the mapping, the endpoint paths and this wiring.

## Automation trigger inbox

Remote "run now" and Webhook requests never execute anything on the server. They become rows
in `automation_inbox_events` and the automation's **execution device** picks them up; the
device then runs the same local pipeline a scheduled trigger does. The two entry points are
`POST /v1/automations/run` (browser session or any desktop of the account) and the Webhook
receiver; both call `automation_svc.Inbox().Enqueue`, the single enqueue path, so agrctl's
account executor reuses it too.

**Enqueue.** `Enqueue(ctx, userID, automationSyncID, source, headers, body)` answers
**404** when the automation is missing, tombstoned or undecodable — and also when its live
payload has an empty `execution_device_fingerprint`, because no machine could ever receive
that event. `Enqueue` itself accepts events for a *disabled* automation — disabling stops
the schedule and the Webhook, not a manual or remote run; the Webhook **ingress** is where a
disabled automation is refused (404, see [Automation webhooks](#automation-webhooks)). The event id is a server-generated ULID, the body
is the request body verbatim (valid JSON keeps its structure, non-JSON is stored as a JSON
string, no body is `null`), and `headers` holds the few headers the Webhook receiver kept.
The reply carries the execution device's name (`devices.display_name`, falling back to the
reported name and then to the fingerprint abbreviation) and whether it is online
(`relay_svc.IsDaemonOnline`), which is what the console renders as "sent to <device>" or
"device offline, runs when it comes back (within 24h)".

After the insert, `Enqueue` publishes one `accountchan_svc.FrameTypeAutomationInbox` frame
naming that device fingerprint. A failed broadcast only logs: the row is the authority, and
a device that missed the nudge still polls the inbox on its normal sync rhythm.

**Claim (execution device only).** `POST /v1/automations/inbox/claim` is bound to
`RequireDesktop` and reads the device from the credential. The service resolves the
automations whose **current** live payload names that fingerprint, then the repository, in
one transaction, takes a `SELECT … FOR UPDATE` of the oldest claimable events (not expired,
and either `pending` or `claimed` with an ended lease), up to
`syncwire.AutomationInboxClaimLimit` (50), and marks them `claimed_by` /
`claimed_until = now + syncwire.AutomationClaimLeaseMs` (10 minutes). The locking read is
what keeps two replicas — or a retry — from handing out the same event under a valid lease:
the second transaction waits on the row lock and re-evaluates the predicate against the
committed state. `more` says the next claim has work to do.

The execution device is read from the live payload on every claim and deliberately **not**
stored on the event: changing the execution device therefore hands over the unclaimed events
by itself, and an event leased by the old device becomes available again when its lease runs
out.

**Ack.** `POST /v1/automations/inbox/ack` deletes exactly the rows leased by the calling
device (`user_id` + `claimed_by` + the ids). Unknown, foreign or already handled ids are
harmless — the delete simply matches nothing — so a device that crashed and lost its
bookkeeping can retry without an error loop. Ack happens after the event has been persisted
locally, never before.

**Expiry.** A cron job (`internal/task`, period lock, every 10 minutes) drops events past
`expires_at` (`received_at + 24h`) and, in the **same transaction**, writes one run record
per automation and batch: status `expired`, `trigger` from the oldest event of the group
(mixed sources are rare; the oldest wins), `fired_at` that event's `received_at`,
`item_count` the number of events. A claimed-but-unacked event counts only once its lease
has also ended — the device may still be working on it. Because the record and the delete
share one transaction and the candidate rows are locked, a crash or a second replica sees
either both effects or neither; a retry can never write a second record.

The same job also runs a sweep before the expiry batches: it lists the automations that still
have rows (keyset-paginated distinct queries, `inboxAutomationScanLimit` owners per page, at
most `maxExpireBatch` pages per run) and deletes
every row whose automation is now tombstoned, missing or undecodable, **without** a record —
nobody could open it. That is what makes "deleting an automation discards its queued events"
true before the 24 hours are up; the claim path already ignores those events because it only
resolves live payloads.

**Cap.** At most `automation_entity.MaxPendingInboxEventsPerAutomation` (500) rows may queue
per automation. Past that, `Enqueue` answers **429** with `code.AutomationInboxFull`; already
queued events are never dropped.

**Content boundary.** The body and headers are trigger payloads, not
conversation content: they are deleted on ack or expiry and never mirrored (the privacy guard
in `internal/api/savedsession` lists the column with its reason).

**Not version gated.** Like the run-report endpoint, the inbox endpoints are outside the sync
contract-version group: they are account-side HTTP, and the desktop has nothing to downgrade
to on 426.

## Automation webhooks

A webhook is **one row per automation** in `automation_webhooks`: the address token's
SHA-256 digest (unique, and the only way the public ingress finds the row — the request
carries no account), the token and the optional signing secret as `providerkey` ciphertexts,
and the timestamps. The plaintext token is never stored: a nonce-bearing ciphertext is what
keeps the address visible and copyable forever, and the digest is what a lookup can be indexed on.

**Encryption binding.** Both ciphertexts are sealed under their **own purpose**
(`providerkey.PurposeAutomationWebhook`) *and* a reference that binds (account, automation,
object class). A sealed value moved to another row — another account, another automation, or
a provider-key payload — does not open. `engine_svc.InstallMasterKey` explicitly installs the
verified master key set once via `providerkey.SetDefaultKeys`, and `providerkey.CipherFor`
derives this purpose's subkey from that installed set (deriving via `Keys.Cipher` has no
side effect, and clearing the default clears both). Startup key rotation covers
`automation_webhooks` alongside providers through `bootstrap.EnsureEncryptionKeys`
(`automation_svc.CheckWebhookKeys` / `ResealWebhookKeys`), keeping `token_digest` unchanged
and leaving empty secrets empty.

**Management** (`POST /v1/automations/webhook`, `…/webhook/rotate`, `…/webhook/secret`) is
browser session (`SessionOrAccountAuth`, so CSRF and the origin check apply) or a desktop
device; `cli` devices and personal tokens get 403 before the body is bound. Every response
carries `Cache-Control: no-store` — including 401/403/429 — because it carries the address.
`webhook` creates the row on first call, but only for the account's live, decodable
automation payload whose `webhook_enabled` is true: a missing one is **404**, a payload with the
trigger off is **400** `code.AutomationWebhookDisabled`, and an already-disabled *automation*
still shows (and can rotate) its address — disabling stops triggering, it does not hide the
address. The URL is `public_url` (trailing slash trimmed) + `/v1/automations/hook/` + token;
a deployment without `public_url`, or without an encryption key, answers **503**
`code.AutomationWebhookUnavailable` instead of handing out a half-built address. `rotate`
replaces the row's digest and ciphertext in place, so the old address stops matching on the
next lookup — immediately, for every replica, because nothing is cached. `secret` accepts up
to 256 bytes (over that: 400 `code.AutomationWebhookSecretTooLong`), `""` clears it, and the
plaintext is never returned: the response carries `has_secret` only.

**Ingress** (`POST /v1/automations/hook/:token`) is public: no auth, no CSRF, no CORS. The
order is fixed, cheapest and least revealing first:

1. Two Redis limits, both read from the runtime settings per request like every other limit:
   per source IP (`automation_hook_per_ip`, default 600/min — a scanner with random tokens
   can only be stopped here) and per token **digest** (`automation_hook_per_token`, default
   60/min, so the raw token never reaches Redis). Over either: **429** with `Retry-After`.
2. Token shape, then a lookup by digest. Unknown, rotated-away, deleted, disabled,
   webhook-off, undecodable payload and "no execution device" all collapse into **the same
   byte-for-byte 404** (`{"error":"not found"}`): a stranger must not learn whether a token
   ever existed.
3. The body, read here and not before: over `syncwire.AutomationEventBodyLimit` (256 KiB) is
   **413**, decided from the declared length without reading, or by reading exactly one byte
   past the limit for a chunked body. An unknown address therefore never has its body read.
4. If a signing secret is set, `X-Hub-Signature-256` must be `sha256=<hex HMAC-SHA256(secret,
   raw body)>`; missing or wrong is **401**. The comparison is `hmac.Equal` over the raw body
   bytes — parsing and re-encoding the JSON would produce a signature nobody sent.
5. Otherwise the event is enqueued (`source=webhook`, the same `Inbox().Enqueue` path remote
   runs use) and the answer is **202** with the contract's plain `{"eventId":"…"}` — not the
   `code/msg/data` envelope. A full inbox (500 pending events for that automation) answers
   **429** `code.AutomationInboxFull` with the same `Retry-After`, so the source backs off
   instead of refilling the queue.

Other methods on that path answer **405** with `Allow: POST`. `NoStore()` is on the whole
group: a proxy must not cache any of these answers.

**Header and body trimming.** Kept headers are `Content-Type`, `User-Agent`, `X-GitHub-Event`,
`X-GitHub-Delivery` and any other `X-*-Event` / `X-*-Delivery`; each value is cut to 1 KiB on
a rune boundary, at most 20 are kept, and the signature, `Cookie` and `Authorization` are
never kept. Names are net/http's canonical spelling (`X-GitHub-Event` → `X-Github-Event`) and
consumers compare them case-insensitively. The body is stored verbatim as JSON when it parses
(an empty body becomes `null`, a non-JSON body becomes a JSON string with invalid UTF-8
replaced) — see `automation_entity.encodeEventBody`.

**The token must not be logged.** The token is in the URL path, and cago's request logger
records `URL.Path` as the *first* handler in the chain, before any business middleware. So
`router.go` prepends `middleware.RedactPathToken` with `middleware.InstallBeforeRequestLog`
(in front of cago's logger, which is why it is not a plain `Use`): the access log line reads
`/v1/automations/hook/<redacted>` while gin's route parameter keeps the real token for the
handler. Business logs in this area never print the token, the ciphertexts, the signing
secret, the request headers or the body.

## Product invariants

Rules that hold across features. A change that breaks one needs the user's agreement first.

- **Administrators see metadata only** — never conversations, project or agent names, working directories, synced payloads or provider names, addresses and keys. Device names, User-Agents, IPs and token names are operational metadata and are visible. Every administrator write is audited; if the audit record cannot be written, the write does not happen.
- The encryption master key and the GitHub OAuth secret are never in the database or in a response.
- The server runs no agent, automation, script or plugin, stores no plugin secret and proxies no request for a plugin. The desktop's message queue passes through the relay without being stored or logged.
- Activity statistics are off by default. For an account that has not turned them on, no usage is requested from its machines and none is stored. Usage carries dates, dimensions and numbers only.
- Turning the account signals off entirely leaves every feature correct, only slower (the 30-second fallback poll). `refresh(null)` — on connect, reconnect and fallback — is therefore never batched while the page is visible.
- A mirrored frame is never lost on write: what cannot be projected is stored with its original bytes.
- An account's sync version numbers are allocated and committed in one transaction, so version order is commit order; a device's cursor would otherwise pass a write it never received.
- A forwarded app never obtains the console's session, CSRF token or relay ticket, and a forwarding host answers nothing but forwarding. A visitor of a shared app reaches that app only.
- The console never sends a message twice: one that may have left the browser is not resent automatically. What the user typed is stored and sent unchanged.
- Only a 401 means signed out; network errors, timeouts and 5xx do not. After sign-out, a 401 or an account switch, nothing of the previous account stays in the browser.

## How to add an X

**An endpoint**
1. Request/response structs with `mux.Meta` in `internal/api/<domain>/`.
2. Write the failing test first ([testing.md](testing.md)).
3. Controller method in `internal/controller/<domain>_ctr/`.
4. Bind it into the right middleware group in `internal/api/router.go`.

**A service** — interface + `var defaultX = &xSvc{}` + accessor in
`internal/service/<domain>_svc/`. Needs startup config? Add `SetDefault` and wire it in
`bootstrap.RegisterDefaults`.

**A repository** — interface + `Register`/accessor/`New` + `//go:generate mockgen`,
then `make mock`, then register it in `cmd/server/main.go`.

**A table** — follow [develop.md](develop.md#migrations).

**An error code** — add to `internal/pkg/code/` (segment 30000+) with zh and en strings,
raise with `i18n.NewError(ctx, code.Xxx)`.

## Error handling

Two channels, deliberately separate:

- **OAuth / RFC 8628 errors** — `device_svc.OAuthError` → `device_ctr.oauthErrToHTTP` →
  `middleware.AttachOAuthErrorFields` injects the spec-mandated fields. Device-flow
  endpoints must return errors this way, or clients cannot interpret them.
- **Everything else** — `i18n.NewError(ctx, code.Xxx)`, which carries the localized message.
  The language is the one the request's `Accept-Language` names as its first tag, when that
  tag is exactly a bundle's (`en`, `zh-CN`; `middleware.Language`) — agrctl and agentred's ctl
  proxy send `en`. Anything else, including a browser's region tag such as `en-US`, gets the
  `zh-CN` default.
