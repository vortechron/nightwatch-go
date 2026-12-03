# nightwatch-go

Docs: https://go.vortechron.com/nightwatch

An OpenTelemetry based Nightwatch client for Go, Goravel and Laravel Go. A Go app that uses it reports into
[Omni](https://omni.vortechron.com) (a Nightwatch compatible receiver) with the same record shapes as
`laravel/nightwatch` v1.30.3, so Omni's dashboards work unchanged.

nightwatch-go is an independent project. It is not made by, affiliated with or endorsed by
Laravel. "Laravel" and "Laravel Nightwatch" are trademarks of Laravel Holdings Inc.

```
OpenTelemetry spans + logs  ->  translator  ->  background sender  ->  POST /api/omni/ingest
(Goravel already makes them)    (Nightwatch      (batch, gzip, retry)
                                 records)
```

## Install

```sh
go get github.com/vortechron/nightwatch-go@latest
```

Needs Go 1.26 (the `laravelgo` module needs Go 1.27). The core package `nightwatch` does not import Goravel. The subpackage
`github.com/vortechron/nightwatch-go/goravel` does.

## Laravel Go wiring

A [Laravel Go](https://go.laravel.com) application (`go.laravel.com` v0.1.0, Go 1.27) uses the nested module
`github.com/vortechron/nightwatch-go/laravelgo`. Laravel Go and Goravel cannot build in one module, so it has its own
`go.mod`.

```sh
go get github.com/vortechron/nightwatch-go/laravelgo@latest
```

```go
// main.go
options := bootstrap.Options()
nwlaravel.Install(&options) // adds the package and sets options.TracerProvider
laravel.Run(options)
```

Set `NIGHTWATCH_TOKEN` and `NIGHTWATCH_BASE_URL` in the app's `.env`: the adapter reads its settings from the
environment Laravel reads, when Laravel starts. Append `nwlaravel.Identify(...)` after `auth.Session` to send the
signed-in user. It sends `request`, `query`, `outgoing-request`, `exception`, `user`, `command`, `job-attempt`,
`scheduled-task`, `cache-event`, `mail` and `log` records. It does not send `queued-job` or `notification` yet.
Details and every gap: [docs/laravel-go.md](docs/laravel-go.md).

## Goravel wiring

1. Add the provider last in `bootstrap/providers.go`. It binds the client in Goravel's container (key
   `nwgoravel.BindingClient`, read it with `nwgoravel.ClientFrom(app)`; there is no package level client), points
   telemetry at Nightwatch, starts the sender, wraps cache, schedule, console commands and queue jobs, and flushes on
   shutdown. Use `&nwgoravel.NightwatchServiceProvider{Config: &cfg}` to pass a hand built `nightwatch.Config`.

```go
import nwgoravel "github.com/vortechron/nightwatch-go/goravel"

&telemetry.ServiceProvider{},
&nwgoravel.NightwatchServiceProvider{}, // after the framework providers
```

2. Add the HTTP middleware (Goravel's telemetry middleware first, ours second). The filter lets every request open
   its span, so an ignored path (see `NIGHTWATCH_IGNORE_PATHS`) is dropped as a whole execution:

```go
WithMiddleware(func(m configuration.Middleware) {
    m.Append(
        telemetryhttp.Telemetry(telemetryhttp.WithFilter(nwgoravel.IgnoreFilter(facades.App))),
        nwgoravel.LazyMiddleware(facades.App),
    )
})
```

   Without the filter the middleware still drops an ignored request (it tags the span and the translator sends
   nothing for it), but Goravel has already started a span.

3. Set `NIGHTWATCH_TOKEN` and `NIGHTWATCH_BASE_URL` (your Omni host) in `.env` or in the process environment. The
   provider reads every `NIGHTWATCH_*` setting (and `LOG_LEVEL`) through Goravel's config, which knows `.env` (Goravel
   does not export `.env` to the process), and falls back to the process environment. Values in `Config` win over both.

The provider refuses to start (panics at boot with `ErrExporterConflict`) when `telemetry.traces.exporter` or
`telemetry.logs.exporter` already names another exporter, because Goravel allows one exporter per signal. Leave
`OTEL_TRACES_EXPORTER` and `OTEL_LOGS_EXPORTER` empty. It also tightens the span and log batch processors to export
at least every 500 ms, so children that end just after their request still count.

Where Goravel's API carries no `context.Context`, wrap per request. Go has no request-global state, so the
context has to be passed; Goravel's `Queue().Job(...).Dispatch()` and `Mail().Send()` cannot be wrapped globally
(no ctx to link to), and a provider level wrap would only create records with no execution:

```go
nwgoravel.Queue(ctx, facades.Queue()).Job(&jobs.Send{}, args).OnQueue("mail").Dispatch() // keeps trace and user; also Chain(...)
nwgoravel.Mail(ctx, facades.Mail()).To(addrs).Send(m)                                     // mail record
facades.Cache().WithContext(ctx).Get("k")                                                 // cache-event (global wrap)
```

These wrappers (`Queue`, `Mail`, `Cache`, `Transport`) trace only when `ctx` belongs to a Nightwatch execution: a
request that went through the middleware, a command, a job attempt or a scheduled task (`nightwatch.Active(ctx)`).
With a disabled client nothing is ever marked, so they are pure pass-through: `Queue` and `Mail` return the very same
object, no envelope argument is added and no span is made. The same holds for code that runs outside any execution
(a bare goroutine with `context.Background()`), which has no execution to attach to anyway. When the client is
disabled the provider also leaves the cache, schedule and artisan alone, and only installs `TolerateEnvelopes` on the
job registry: a worker that does not trace still removes the envelope that a tracing dispatcher added, so a job
handles the same arguments with and without it.

Every worker that runs these jobs must run the provider too: the trace travels as a trailing job argument that the
wrapped job removes before your `Handle` runs. The argument is a string `nwtp2|<traceparent>|<job id>|<connection>|<queue>|<user>|<sync>|<crc32>`;
only a last argument that passes the strict check (tag, W3C traceparent, UUID, checksum) is removed. Evidence for
this choice: Goravel's `ConvertArgs` silently drops an argument with an unknown `Type`, so a dedicated type would
never reach `Handle`; and `Handle(args ...any)` is the only place the framework gives a job anything.

A job that does database or HTTP work implements `HandleContext(ctx, args...)` (`nwgoravel.ContextJob`) so that
work joins the trace. Use `facades.Orm().WithContext(ctx)` and `facades.Log().WithContext(ctx)` in handlers.
For outgoing HTTP use `&http.Client{Transport: nwgoravel.Transport(nil)}`.

Report errors with `nightwatch.ReportError(ctx, err)` (unhandled) or `nightwatch.ReportHandled(ctx, err)`.
Set the user with `nwgoravel.WithUserResolver` on the middleware, or `nightwatch.SetUser(ctx, user)`.

A complete app lives in [`example/goravel`](example/goravel).

## Environment

Same names as the PHP package.

| Variable | Default | Meaning |
|---|---|---|
| `NIGHTWATCH_ENABLED` | `true` (needs a token) | Master switch |
| `NIGHTWATCH_TOKEN` | none | App token. No token means disabled |
| `NIGHTWATCH_BASE_URL` | `https://nightwatch.laravel.com` | Omni host. Ingest URL comes from `POST /api/agent-auth`, fallback `/api/omni/ingest` |
| `NIGHTWATCH_INGEST_URL` | none | Skip discovery and post here |
| `NIGHTWATCH_DEPLOY` | empty | Deploy id |
| `NIGHTWATCH_SERVER` | hostname | Server label |
| `NIGHTWATCH_REQUEST_SAMPLE_RATE` | `1.0` | Chance a request execution is kept (decided from the trace id, so a job follows its request) |
| `NIGHTWATCH_COMMAND_SAMPLE_RATE` | `1.0` | Commands, and jobs not started by a request |
| `NIGHTWATCH_SCHEDULED_TASK_SAMPLE_RATE` | `1.0` | Scheduled tasks |
| `NIGHTWATCH_EXCEPTION_SAMPLE_RATE` | `1.0` | A dropped execution with an unhandled exception is kept with this chance |
| `NIGHTWATCH_IGNORE_QUERIES`, `_OUTGOING_REQUESTS`, `_CACHE_EVENTS`, `_MAIL`, `_NOTIFICATIONS` | `false` | Skip that record type. Skipped records are not counted on their execution either, as in Laravel |
| `NIGHTWATCH_IGNORE_SCHEDULED_TASKS` | empty | Comma separated names of scheduled tasks that are not recorded: no task record and nothing that runs inside it. A scheduler callback has no context, so it must pass `nwgoravel.TaskContext(facades.Schedule(), name)` to the calls it makes, or they are records with no execution |
| `NIGHTWATCH_IGNORE_PATHS` | empty | Comma separated request path globs that are not recorded at all: no request record, no queries, logs or exceptions of it, nothing in the counters. Example `/build/**,/favicon.ico`. See "Ignoring paths" below for the exact rules. Add more in code with `nwgoravel.WithIgnorePaths(...)` |
| `NIGHTWATCH_LOG_LEVEL` | `LOG_LEVEL` or `debug` | Minimum log level sent |
| `NIGHTWATCH_REDACT_HEADERS` | the six below | Extra header names to redact. Always redacted: Authorization, Cookie, Proxy-Authorization, Set-Cookie, X-CSRF-TOKEN, X-XSRF-TOKEN. Values become `[redacted]`, at capture time and again before send |
| `NIGHTWATCH_REDACT_QUERY` | the defaults below | Extra query parameter names to redact. Always redacted (any case): password, password_confirmation, token, access_token, refresh_token, id_token, api_key, apikey, key, secret, client_secret, signature, code, auth |
| `NIGHTWATCH_CAPTURE_REQUEST_PAYLOAD` | `false` | Keep the body of 500 responses (JSON, up to 64 KB, redacted before it leaves the middleware) |
| `NIGHTWATCH_REDACT_PAYLOAD_FIELDS` | `_token,password,password_confirmation` | Fields blanked in a captured body, at any depth |
| `NIGHTWATCH_CAPTURE_EXCEPTION_SOURCE_CODE` | `true` | Add the 5 lines around each frame for the first 10 application frames whose file can be read (never the standard library or `/pkg/mod/`); `null` otherwise |

Sender behaviour: batch at 500 records or 5 s, gzip, `Idempotency-Key` per batch (reused on retry), retry on
network errors, 429 and 5xx with backoff (at least `Retry-After`, 5 minutes at most), at most `MaxRetries` (5)
retries or `MaxRetryTime` (2 min) per batch and then the batch is dropped and counted so one stuck batch cannot block
the next, drop other 4xx with one log line, pause 15 minutes on 402, at most `MaxBuffered` (5000) records in a ring
buffer (oldest dropped and counted; 0 means the default, never unbounded). `Enqueue` never blocks and is O(records).
On `Shutdown` a failing batch gets one final attempt and is then dropped; when the context ends first the rest is
dropped and counted; `Enqueue` after `Shutdown` is dropped and counted. `Client.Stats()` reports pending, dropped, refused
(by an `OnIngesting` listener) and the translator counters.

Translator bounds (config fields, defaults in brackets): `RootGrace` (1 s) a finished execution waits for late logs
and spans before it is sent; `TraceMaxWait` (10 s) for a root that never ends; `MaxTraces` (2000), `MaxSpansPerTrace`
(2000), `MaxOwners` (50000). Over a cap the oldest trace is sent as an orphan or the extra span is dropped, always
counted in `Client.Stats().Translator`. A child that still arrives after the grace period is sent alone and counted as
a late child (the counters on its execution then miss it). Records are built and sent outside the translator's lock.

## Ignoring paths

`NIGHTWATCH_IGNORE_PATHS=/build/**,/favicon.ico` keeps static assets out of Omni. Rules:

- A pattern is matched against the whole path, case sensitive. The path is the one the router routes on: the
  request's decoded `URL.Path`, which never contains the query string.
- `*` matches any characters except `/` (one path segment). `**` matches any characters including `/` (any depth).
  Everything else matches itself.
  - `/build/*` covers `/build/app.js` but not `/build/assets/app.js`; `/build/**` covers both.
  - Neither covers `/build` itself. `/favicon.ico` covers only `/favicon.ico` (not `/favicon.ico/`).
  - `/*.png` covers `/logo.png` only; use `**.png` for every png at any depth.
- Nothing is cut or cleaned. A `?` or `#` in the path is a normal character: `/favicon.ico%3Fanything` decodes to
  `/favicon.ico?anything` and is not the favicon, so it is recorded. A path with a `.` or `..` segment or an empty
  segment (`//`) is never ignored, whatever the patterns say.
- An ignored request is still an execution, and it is dropped as a whole: its queries, cache events, outgoing
  requests, logs, exceptions, mail and queued jobs leave no record. For that, `IgnoreFilter` lets every request
  open its span (it used to return false for ignored paths). Without the span the queries of an ignored request
  were roots of their own and reached Omni as query records with an empty execution.

## Filtering, sampling, redaction and context

The Laravel Nightwatch API for these lives on the client (`nwgoravel.ClientFrom(app)` in a service provider's
`Boot`) and in package functions. Details and examples: https://go.vortechron.com/nightwatch/filtering.

- Filter callbacks: `RejectQueries`, `RejectCacheEvents`, `RejectCacheKeys` (PHP-style `/patterns/` or exact keys),
  `RejectMail`, `RejectNotifications`, `RejectOutgoingRequests`, `RejectQueuedJobs`. A rejected record is not counted.
- Redaction callbacks: `RedactRequests`, `RedactQueries`, `RedactCommands`, `RedactCacheEvents`, `RedactMail`,
  `RedactOutgoingRequests`, `RedactExceptions`. Only the fields Laravel lets a callback change are used, and the
  built-in redaction runs again afterwards. A callback that panics drops its record (it is never sent unredacted).
- Sampling: `nightwatch.Sample(ctx, rate)`, `DontSample(ctx)`, the route middleware `nwgoravel.Sample(rate)`,
  `SampleAlways()`, `SampleNever()`, `client.SampleScheduledTask(name, rate)`, and Laravel's vendor command rule
  (`CaptureDefaultVendorCommands(false)`, off by default so upgrading changes nothing).
- Inline filtering: `nightwatch.Ignore(ctx, fn)`, `ctx = nightwatch.Pause(ctx)`, `ctx = nightwatch.Resume(ctx)`. Jobs
  queued from a paused or sampled-out execution have a sample rate of 0 in the worker: kept only when they fail.
- Context: `nightwatch.AddContext(ctx, key, value)` fills the `context` column of the execution.
- Rate limiting: `client.OnIngesting(func(nightwatch.IngestingEvents) bool)` can refuse a batch before it is sent.
- `client.HandleUnrecoverableErrorsUsing(fn)` gets panicking callbacks and every dropped batch (`ErrBatchDropped`).
- Query records carry the file and line that ran them (`nightwatch.QueryCallerProcessor`, registered by the
  provider), and request records the route name and handler from Goravel's route info.

## What never reaches Omni

Records are built from the attributes the application sets on spans and log lines, and from nothing else:

- `context.Context` values are never read or copied. Go cannot list them, and no code here asks for one by key.
- Nothing is printed with `%v` or `%+v`. A panic value that is not an error or a string is reported by its type
  only (`panic: struct { ... }`), so a panic with a request or a user inside cannot leak it.
- Log lines: the attributes `request`, `response`, `user`, `owner`, `trace`, `headers`, `cookies`, `ctx`, `context`
  and `root` are dropped (Goravel's debug log attaches the request context under these names). Any key that looks
  secret (contains password, secret, token, authorization, cookie, api_key, credential, session, or is in the redact
  lists) has its value replaced with `[redacted]`, at any depth. Strings are cut at 2 KB, nesting at 4 levels and the
  whole context at 32 KB.
- Exceptions carry the error message, the Go type, the stack and source lines. An error message is whatever the
  application wrote into it; do not put secrets into error text.
- Headers, URL query values and captured payloads are redacted (see the environment table).

## Span to record mapping

Standard OpenTelemetry names are used where they exist. Nightwatch only fields use `nightwatch.*` attributes
(constants in `attrs.go`). A trace is held until its root span ends (10 s at most), then the execution record
and its children are sent together.

| Record | Made from | Execution root |
|---|---|---|
| `request` | server span with `http.request.method` (Goravel telemetry middleware) plus `http.route`, `url.path`, `http.response.status_code`, sizes | yes |
| `query` | client span with `db.query.text` (Goravel database instrumentation) | child |
| `outgoing-request` | client span with `http.request.method` and `url.full` (`nwgoravel.Transport`) | child |
| `exception` | span event `exception` (`ReportError`, `ReportHandled`, Goravel middleware, panics) | child |
| `log` | OpenTelemetry log record (Goravel `otel` log channel), linked by span id | child |
| `queued-job` | span with `nightwatch.record=queued-job` (`StartJobDispatch`, `nwgoravel.Queue`) | child |
| `job-attempt` | span with `nightwatch.record=job-attempt` (`StartJobAttempt`, wrapped jobs) | yes |
| `command` | span with `nightwatch.record=command` (`StartCommand`; every `artisan` run, including built-in commands such as `schedule:list`, flushed before the process exits) | yes |
| `scheduled-task` | span with `nightwatch.record=scheduled-task` (`StartScheduledTask`; registered `Schedule().Call` and `Schedule().Command` events, the latter also yields a `command` record) | yes |
| `cache-event` | span with `nightwatch.record=cache-event` (`StartCache`, `WithContext(ctx)` caches). Only what Laravel records: `hit`/`miss` for Get, Has and the read inside Pull and Remember; `write`/`write-failure` for Put and Forever (and the write inside Remember); `delete`/`delete-failure` for Forget (and the one inside Pull, which always forgets). `Add`, `Increment`, `Decrement` and `Lock` record nothing, like Laravel's `add()` on a store that has one, so a set-if-missing on an existing key never shows as a failed write | child |
| `mail` | span with `nightwatch.record=mail` (`nwgoravel.Mail`) | child |
| `notification` | span with `nightwatch.record=notification` (`StartNotification`) | child |
| `user` | `enduser.id` plus `nightwatch.user.name` or `.username`, once per id | none |

`trace_id` is the OpenTelemetry trace id written as a UUID. `execution_id` is the trace id for requests, commands
and scheduled tasks, and the attempt id for jobs. The trace travels into queued jobs as a W3C `traceparent` in
a trailing job argument that the wrapped job removes before your `Handle` runs.

## Changelog

### laravelgo v0.5.0

- Added: `log` records for Laravel Go. The adapter registers a `slog` handler with `app.LogHandler`, so every line the
  application writes goes to Omni, linked to its request, command or job by the span in the line's context. Groups become
  nested objects in `context`. The level is `NIGHTWATCH_LOG_LEVEL`, else the base level of `LOG_LEVEL` (a per-package
  list such as `info,web=debug` gives `info`; `warn` is `warning`), else `info`. Two sources are left out: lines
  nightwatch-go itself logs, and Laravel's own lines below `warning`, which Omni already has as records. Laravel's
  warnings and errors, such as a failed job attempt, are kept.
- Added: `mail` records for Laravel Go, from Laravel's `mail.render` and `mail.send` spans. `class` is the mailable's Go
  type, `to` is the number of all recipients (To, CC and BCC), and `subject`, `cc`, `bcc` and `attachments` are empty
  because Laravel never exports them. A queued email sent by a worker has no `class`, because its render ran in another
  process.

### v0.4.0 (2026-12-03)

- Changed (breaking for custom wiring): the root package no longer imports the OpenTelemetry log API. `Client.LogExporter()`
  and `Translator.LogExporter()` are gone; use `otellogs.NewExporter(client.Translator())` from the new package
  `github.com/vortechron/nightwatch-go/otellogs`. `Translator.AddLogs` now takes `[]nightwatch.LogRecord` in place of
  `[]sdklog.Record`. Goravel apps that use `nwgoravel` need no change: `nwgoravel.LogExporter` and `ConfigureTelemetry`
  are the same. Why: Laravel Go needs `go.opentelemetry.io/otel/log` v1.47, which removed `log.Value`, so the root
  package could not build next to it.
- Added: `nightwatch.LogRecord`, `nightwatch.PSRLevel` and `Client.AddLogs`, to send log lines without the OpenTelemetry
  log API.
- Added: the `laravelgo` module, an adapter for Laravel Go (`go.laravel.com` v0.1.0): `nwlaravel.Install` and
  `nwlaravel.Identify`. See "Laravel Go wiring" and `docs/laravel-go.md` for what it sends and what it cannot send yet.
- Added: `nightwatch.RecordExceptionWithStack`, to report an error with a stack the caller already has (a recovered
  panic), or with none.
- Upgrade note: `docs/upgrade.md`.

### v0.3.0

- Added: Laravel's filter and redaction callbacks (`RejectQueries` ... `RejectQueuedJobs`, `RedactRequests` ...
  `RedactExceptions`), `RejectCacheKeys`, and Laravel's vendor command and cache key lists (opt-in).
- Added: `Sample`, `DontSample`, the `nwgoravel.Sample` route middleware and `SampleScheduledTask`.
- Added: `Ignore`, `Pause`, `Resume` and `Paused`. A job queued from a paused or sampled-out context carries an
  unsampled traceparent; its attempt has a sample rate of 0 and is sampled again at the exception rate when it fails,
  as in Laravel, also under a parent-based sampler. An execution has one pause marker, and ignored spans are dropped
  as they arrive, so they never fill the trace's span limit.
- Added: `AddContext`; execution records now carry it in `context` (an empty object before). The context is one span
  attribute (`nightwatch.AttrContext`), so many keys never push out the status code, and trimming is linear.
- Added: `OnIngesting`, `Stats().Refused`, `HandleUnrecoverableErrorsUsing` and `ErrBatchDropped`.
- Added: query `file` and `line` (`QueryCallerProcessor`, `nwgoravel.RecordQueryLocations`), and `route_name` and
  `route_action` from Goravel's route info. Both were empty before. The application is found by the main module in the
  build information, so builds in `/go/src/app` and with `-trimpath` work; a `replace`d module counts as a dependency.
  The stack is not read when queries are ignored or paused.
- Changed: exception source lines follow the same main module rule.
- Fixed: `OnIngesting` listeners get a deep copy (`route_methods` was shared).
- Fixed: docs said a skipped record type was still counted; it is not, as in Laravel. Doc comments of `Frame.Code`
  and `PathIgnored` corrected.

### v0.2.6

- Docs: Laravel-style docs for go.vortechron.com.

### v0.2.5

- Added: `NIGHTWATCH_IGNORE_SCHEDULED_TASKS` (and `nwgoravel.IgnoreTasks`) drops a whole scheduled task, and
  `nwgoravel.TaskContext(schedule, name)` gives a scheduler callback the context of its run. Before, the queries of
  a scheduled callback (which has no context parameter) were records with an empty execution.
- Fixed: queries run by an ignored request (for example an ingest door that uses the database) were sent as query
  records with an empty `execution_id`. `IgnoreFilter` now returns true for every request, so the telemetry
  middleware opens the span and the ignored execution is dropped with everything under it. Wiring that already uses
  `IgnoreFilter` needs no change.

## Tools

```sh
go run ./cmd/omni-capture -addr 127.0.0.1:2601 -dir ./capture   # fake Omni; same decoder rules as Omni
go run ./cmd/nwdiff -golden ./golden -go ./capture [-allow allow.txt]   # compare two capture folders
```

`omni-capture` also works for the PHP agent (`NIGHTWATCH_BASE_URL=http://127.0.0.1:2601`). `nwdiff` exits 1
when the Go side lacks a type or field, has a JSON type that differs from Laravel's, has a bad `_group`
length, or has a child whose `execution_id` has no execution record. The allow list has lines like
`type:log` or `field:request.route_name`.

## Develop

```sh
golangci-lint run ./... && go vet ./... && go test -race ./...
cd example/goravel && go test -run TestExample .   # needs Redis (DB 15); starts and stops its own processes
```

## Differences from the PHP package

- `NIGHTWATCH_REDACT_HEADERS` adds names to the always-redacted six; PHP replaces its list. Redacted values are
  `[redacted]`; PHP writes `[N bytes redacted]` and keeps the auth scheme and cookie names.
- URL query secrets are redacted: values of password, token, access_token, api_key, signature, code and similar
  parameters (see `NIGHTWATCH_REDACT_QUERY`) become `[redacted]` in the request `url` and in outgoing request
  URLs, at capture time and again in the translator. The other parameters are kept and the query is re-encoded
  with sorted keys; a query that cannot be parsed is dropped. PHP sends the full URL unredacted.
- `NIGHTWATCH_INGEST_URL` (Go only) skips `POST /api/agent-auth`; the PHP package has no such setting.
- `execution_stage` is always `action` for children (PHP names the middleware, render and other stages); the
  request's `bootstrap`, `render`, `sending` and `terminating` are 0 and `action` is the whole time.
- Vendor commands and vendor cache keys are recorded unless `CaptureDefaultVendorCommands(false)` and
  `CaptureDefaultVendorCacheKeys(false)` are called; Laravel leaves them out by default.
- `AddContext` data is not carried into queued jobs, has secret looking keys redacted, and an oversized context keeps
  the values that fit instead of being cut. The full list is in `docs/differences.md`.
- Sampling is decided from the trace id, so a request and the jobs it queued agree; PHP rolls dice per execution.
- Exceptions: each reported error counts, like PHP. The one skipped event is Goravel's own echo of an error this
  client already recorded with a stack (same span, same message, echo has no stack), once per original.
- A request the client aborted (the browser left, or Inertia cancelled the visit) is still recorded, but its
  `context canceled` errors are not sent as exceptions. Go cancels the request context when the client leaves, so
  every query still running fails; PHP keeps running, so Laravel never reports these. Other errors of the same
  request still count, and a cancel error in a request the client did not abort still counts.
- A stack-less exception (for example one Goravel's middleware recorded) uses the span name as file and groups by
  class, span and message, so distinct errors do not collapse. Use `ReportError` for a real stack.
- Exception `class` is the Go type (`*errors.errorString`); `*fmt.wrapError` is unwrapped; panics are class `panic`.
- Payload capture reads only JSON bodies up to 64 KB and keeps them for 500 responses only.
- Job attempts: the attempt number is counted per job id in one worker, because Goravel passes it neither to `Handle`
  nor anywhere a wrapper can see before the run (the worker's `tries` is a local variable; it only reaches
  `ShouldRetry`, after the run). A job queued with the sync driver is not a job attempt (Nightwatch records none).
- Mail `mailer` is `smtp` (the only transport Goravel's mailer has) unless you pass a name to `nwgoravel.Mail`.

## Known gaps

- Notifications are not recorded automatically: the package that sends them has to call `nightwatch.StartNotification`.
- `Cache().Lock`, `Add`, `Increment` and `Decrement` are not recorded (as in Laravel). Cache calls without `WithContext(ctx)` are not recorded.
- Queue dispatch and mail need `nwgoravel.Queue(ctx, ...)` and `nwgoravel.Mail(ctx, ...)`; see above for why.
- A worker without the provider would hand the trailing envelope string to `Handle`.
- Goravel's mailer always sends SMTP AUTH, which a plain Mailpit refuses (the example's test brings a fake SMTP).
- Goravel's own HTTP client (`enable_telemetry`) is recorded only when the response body is read: otelhttp ends the
  span on body read or close. `nwgoravel.Transport` ends it when the response arrives.
- The scheduler and queue worker run callbacks with no context, so work inside a plain `Schedule().Call` closure is
  not linked to its task; jobs get a context through `ContextJob.HandleContext`.
