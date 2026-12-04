# Observability

Three signals are wired through cago: logs answer "what happened", metrics answer "how
much and how often", and traces answer "where did this request spend its time". Logs and
metrics are registered at startup; trace export depends on `trace` configuration.

## Logging

**`logger.Ctx(ctx)` is the only logging entry point.** It is cago's zap wrapper, and it
carries request-scoped fields (including trace correlation) that a bare logger does not.

```go
import (
	"github.com/cago-frame/cago/pkg/logger"
	"go.uber.org/zap"
)

logger.Ctx(ctx).Error("cleanup device_flow_codes", zap.Error(err))
```

That line is from `internal/task/crontab/cleanup.go` — the shape to copy.

- **Message**: a short, stable, lowercase description. No formatting, no interpolated
  values — those go in fields, where they stay queryable.
- **Fields**: always structured (`zap.String`, `zap.Int64`, `zap.Error`). Never build a
  message with `fmt.Sprintf`.
- Always pass `ctx`. Without it you lose correlation and the log becomes an orphan line.

`fmt.Print*` and `log.Print*` are **banned** by `forbidigo` in `.golangci.yml`. They have
no level, no structure, and never reach the log file, so in production they are equivalent
to not logging.

The single exemption is startup: `cmd/server/main.go` and `internal/bootstrap/cago.go`
run before `component.Core()` has built the logger, so stdlib `log` is all they have. That
window is declared in `.golangci.yml` under `linters.exclusions.rules`.

Logs go to stdout; the shipped config files only set `logger.level`. Add `logger.logFile`
(`enable: true`, `filename`, `errorFilename`) to `configs/config.yaml` when a deployment
really needs files on disk — a read-only root filesystem or a container that only keeps
stdout has nowhere to put them.

### Levels

| Level | Use for |
| --- | --- |
| `Error` | Something failed and a human needs to look. Attach `zap.Error(err)` |
| `Warn` | Degraded but handled — a retry succeeded, a fallback engaged |
| `Info` | State changes worth reconstructing later: device approved, token rotated, user created |
| `Debug` | Development detail. Off in production |

Do not log an error and also return it — the caller will log it too and you get the same
failure three times at three layers. Log where it is handled, return everywhere else.

### Data policy

Sensitive server fields are not log fields. Do not log credentials, authorization or
cookie values, tokens, secrets, complete DSNs, OAuth payloads, raw third-party responses,
or personal data; omit them at the source instead of relying on a generic masking layer.
`zap.Error(err)` is subject to the same rule because an error string can contain the
underlying request or secret. Raw protocol diagnostic frames may be emitted at `Debug`
only when that diagnostic visibility is an explicit feature contract and the frame does
not cross the server-sensitive-field boundary.

### SQL statements

**No bound SQL value reaches a log line from gorm or a span's statement text.** (A value
concatenated into the SQL string itself is not a bound value; never build SQL that way.)
Without this layer, cago's gorm logger fills the statement with values on failure, above
the 200 ms slow threshold, and for every statement at `Info` in debug mode; the gorm
OpenTelemetry plugin records the same filled-in text as `db.query.text`. Both take it from
`Dialector.Explain`.

`cmd/server/main.go` therefore installs `internal/pkg/sqllog` immediately after cago opens
the database and before any other component, so it is in place before the migrations run.
The install replaces the dialector's `Explain` with the statement unchanged — placeholders
only, values never interpolated — and the logger's `ParamsFilter` with the same no-op.
It covers the default database and every database configured under cago's `dbs`; if one
cannot be wrapped (only the MySQL dialector is accepted), startup fails instead of running
unprotected. Installing twice is harmless. `sqllog.Session` reuses the installed layer and
panics if it cannot be installed: returning a session that only carries an error would
still let gorm log the statement with its values.

The logger repeats cago's `Trace` instead of calling it, because gorm finds the caller by
stack depth and an extra frame would make every line point at this package.
`install_test.go` compares the output with cago's, so a cago upgrade that changes it fails.

Everything derived from that database is covered: `db.Ctx`, transactions and nested
transactions (savepoints still work), prepared statements, `Debug()`/debug mode, and
statements with or without tracing. What stays in a log line for a failed or slow
statement: the real caller file and line, the elapsed time, the error, the table, and the
statement with `?` in place of every value. `sync_repo` additionally uses
`sqllog.Session` to put `table`, `userId` and `syncId`/`kind`/`rowId`/`contentHash` into
the log context; those fields belong only to its two tables.

Error text can carry values too. MySQL 1062 quotes the duplicate key value and 1366 quotes
the start of the offending content (both seen on MySQL 8.4.13 and 9.7.4; 1406 and 3140 name
only the column, row or position). When a column cannot be read, `database/sql` quotes the
value it read. The installed logger therefore rebuilds the error text before it writes the
log line or its `error` field, including when the error is wrapped:

- Each known MySQL error number accepts exactly one complete message shape: 1062 keeps the
  key name, 1366 and 1406 keep the column and row, 3140 keeps the column and position. A
  message that does not match completely, or any other MySQL error number, keeps only its
  number and SQLSTATE.
- A `database/sql` scan error keeps the column index and name. gorm's "failed to set value"
  error drops the value and everything after it.
- Any other error (timeouts, connection and context errors, gorm's own errors) keeps its
  text. A new library error that quotes data would need a rule in `sanitizeError`.
- The error value returned to the caller is untouched: `errors.Is`, `errors.As` and
  `*mysql.MySQLError.Number` see exactly what the driver returned.

Rules that keep it true:

- Statements still read the database through `db.Ctx(ctx)` (or a transaction in the
  context). A hand-written statement that bypasses gorm — `sync_repo`'s
  `ReplacePayload` uses `Statement.ConnPool` — also bypasses both logging and tracing,
  so it cannot leak into either.
- The sync tables keep their extra guard: statements against `sync_objects` /
  `sync_avatars` must go through `sync_repo`'s session helpers (`objectSession`,
  `batchObjectSession`, `objectRowSession`, `avatarSession`) and never through a bare
  `db.Ctx(ctx)`. `internal/repository/sync_repo/guard_test.go` fails on a violation,
  including SQL written by hand in another package. It cannot see a table name built at
  run time, or a row passed to another function that writes it.
- A new table needs no per-table work: the startup install already covers it. Do not copy
  a value into a field "for debugging"; the sync fields above are identifiers, not content.

**What is still not covered.**

- **Trace error text.** The OpenTelemetry plugin records `tx.Error` itself as the span's
  exception event and status message, so a span can still contain the value a MySQL or scan
  error quotes, although its statement text cannot. This only matters when tracing is turned
  on (the shipped configs have no `trace` section, so it is off). Treat the trace backend as holding
  personal data before enabling it.
- **Application logs.** Code that logs `zap.Error(err)` itself after a repository call gets
  the untouched driver error and can print its text. When that error may concern personal
  data or credentials, do not log its text.

The span also loses `server.address`: the plugin reads it only from a plain
`*mysql.Dialector`, and every database now uses the wrapper. That is acceptable for a
single-database deployment.

## Metrics

`metric.Metrics` is registered in `cmd/server/main.go`. It installs a gin middleware and
exposes **`GET /metrics`** in Prometheus format — HTTP request counts, durations and status
codes, per route, with no per-endpoint work.

No configuration is needed. Point a scraper at `/metrics`.

For a custom metric, take a meter from the global provider (`otel.GetMeterProvider()`) and
create instruments at package level, not per request. Add one when you can name the
decision it informs — an unused metric is a dashboard nobody reads.

`/metrics` is unauthenticated, which is fine behind an ingress and not fine if the service
is directly exposed. Restrict it at the ingress before going public.

## Traces

After `component.Core()`, `trace.Trace` is registered before database, Redis, business
components and the mux in `cmd/server/main.go`. Order matters: later components and the
mux middleware check `trace.Default()` when wiring tracing.

Configured under `trace:` in `configs/config.yaml`. The example files leave the section
out, which means tracing is off and logs carry no `trace_id`/`span_id`; add it when you
want that correlation, even without a collector:

```yaml
trace:
  type: empty     # grpc | http | empty | noop
  sample: 1
  endpoint: ""
```

`type: empty` is the one to start with: it generates **valid trace_id/span_id without
exporting anywhere**. You get request correlation in logs locally without running a
collector. `noop` generates nothing. Switch to `grpc`/`http`
and set `endpoint` once you have a collector; drop `sample` well below 1 under load.

### `trace.type` must be set explicitly

`cmd/server/main.go` only registers tracing when `trace.type` is one of
`grpc` / `http` / `empty` / `noop`. Anything else logs `tracing disabled: ...` and skips.
That looks defensive but is guarding two real failures:

- **A config with no `trace:` section.** `trace.Trace` scans for it and returns
  `key not found`, which cago turns into a **startup panic** — the service does not boot.
- **Worse, the zero value.** After that failed scan cago **writes the key back into your
  config file with zero values**, leaving `type: ""`. An empty type falls through
  `trace`'s switch to the `default` branch — an OTLP/**gRPC exporter pointed at an empty
  endpoint**, quietly retrying into nothing forever. Nothing errors; you just have a
  background task burning cycles and no traces.

So if you want tracing, set `type` yourself. If you see `tracing disabled` at startup,
that is the message telling you it is not set.

HTTP spans are automatic — the middleware wraps every request, so most of the time you
add nothing. Add a manual span for external calls (GitHub OAuth), expensive queries and
cron jobs, where "it was slow" needs an answer:

```go
import "github.com/cago-frame/cago/pkg/opentelemetry/trace"

ctx, span := trace.StartSpan(ctx, "device_svc.ExchangeToken")
defer span.End()
```

### `StartSpan` panics if the trace component never ran

`trace.StartSpan` → `TracerFromContext` → falls back to `trace.Default()`, which is **nil**
until `trace.Trace` has been registered. There is no nil check, so the call is a
segfault, not a no-op.

In the running server this is fine — `cmd/server/main.go` registers `trace.Trace` before
anything else. **In a unit test it is not.** Any code you cover that calls `StartSpan`
will panic unless the test initializes a provider first:

```go
tp, err := trace.NewWithConfig(ctx, &trace.Config{Type: "empty", Sample: 1})
require.NoError(t, err)
ctx = trace.ContextWithTracer(ctx, tp.Tracer("test"))
// StartSpan is now safe; span.SpanContext().IsValid() == true
```

So weigh a manual span against the test setup it imposes. Prefer the automatic HTTP spans,
and instrument by hand only where the timing question is real.

`trace.LoggerLabel(ctx)` returns `trace_id`/`span_id` as zap fields (two of them, once a
span is active) when you need to correlate by hand.

## Investigating

1. Find the request in the logs; take its `trace_id`.
2. Pull the trace to see which span consumed the time.
3. Check `/metrics` for whether the failure is one request or a rate change.
4. Reproduce under `e2e/scratch/` — see [verification.md](verification.md).
