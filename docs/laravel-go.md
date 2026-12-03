# Laravel Go

## Introduction

[Laravel Go](https://go.laravel.com) (`go.laravel.com`) traces requests, queries, commands, jobs, scheduled tasks, cache calls and outgoing requests with OpenTelemetry. The module `github.com/vortechron/nightwatch-go/laravelgo` gives Laravel a tracer provider whose spans become Nightwatch records, and adds what the spans do not carry: the client address, the route name, ignored paths, reported errors and the signed-in user.

> [!NOTE]
> The adapter is a Go module of its own. Laravel Go and Goravel need different versions of the OpenTelemetry log API, so they cannot build in one module. A Laravel Go application imports `laravelgo` and the root package, and never `goravel` or `otellogs`.

## Requirements

Go 1.27 and `go.laravel.com` v0.1.0.

## Installing the package

```shell
go get github.com/vortechron/nightwatch-go/laravelgo@latest
```

## Wiring the application

Call `Install` in `main.go`, between building the options and running the application:

```go
package main

import (
	laravel "go.laravel.com"

	nwlaravel "github.com/vortechron/nightwatch-go/laravelgo"

	"app/bootstrap"
)

func main() {
	options := bootstrap.Options()
	nwlaravel.Install(&options)
	laravel.Run(options)
}
```

`Install` adds a package to `options.Packages` and sets `options.TracerProvider`. Laravel shuts the provider down when the application exits, which sends what is still waiting, so a short console command loses nothing.

Keep the call in `main.go`, not in `bootstrap/app.go`. Your tests build the application from `bootstrap.Options`, and this keeps them from sending records.

> [!WARNING]
> `Install` replaces Laravel's own OTLP exporter. The `OTEL_*` variables no longer export traces.

## Configuration

Set the token and your Omni host in the application's `.env` file, or in the process environment:

```ini
NIGHTWATCH_TOKEN=your-token
NIGHTWATCH_BASE_URL=https://omni.example.com
```

Laravel's tracing guide warns that `main` runs before Laravel reads `.env`. That does not matter here: the adapter reads its settings when Laravel registers its packages, from the environment Laravel itself reads (the `.env` file beneath the process environment). Every `NIGHTWATCH_*` variable in [Environment Variables](environment-variables) works, including `NIGHTWATCH_IGNORE_PATHS`, the sample rates and the redaction lists. Without a token nothing is recorded and nothing is sent.

To change a setting in code, pass a function. It runs after the environment was read:

```go
nwlaravel.Install(&options, func(cfg *nightwatch.Config) {
	cfg.IgnorePaths = append(cfg.IgnorePaths, "/build/*")
})
```

For the filter and redaction callbacks, keep what `Install` returns. Its client is nil until Laravel has registered its packages, so register callbacks after that, for example in `Options.Services`:

```go
nw := nwlaravel.Install(&options)
// later, once Laravel has started: nw.Client().RejectQueries(...)
```

## The signed-in user

Append `nwlaravel.Identify` to the web middleware group, after the middleware that signs the user in:

```go
Middleware: func(m *laravel.Middleware, _ *config.Config) {
	m.Web.Append(auth.Session[models.User]{})
	m.Web.Append(nwlaravel.Identify(func(r *web.Request) nightwatch.User {
		user := auth.User[models.User](r)
		if user == nil {
			return nightwatch.User{}
		}

		return nightwatch.User{ID: strconv.FormatInt(user.ID, 10), Name: user.Name, Username: user.Email}
	}))
},
```

The request and its queries then carry the user id, and Omni gets a `user` record with the name. `nwlaravel.Identify(nil)` sends only the id Laravel's guard holds (`auth.ID`), without a name. The request that signs a user in carries that user too.

## What is sent

| Record | From |
|---|---|
| `request` | Laravel's server span, plus the adapter's global middleware: host, query string, client address, headers, route name and handler |
| `query` | Laravel's database span. `sql` has `?` in place of every value, as Laravel exports it. `file` and `line` are the application code that ran the query. `connection` is the database system (`sqlite`, `mysql`, `postgresql`) |
| `outgoing-request` | Laravel's HTTP client span |
| `exception` | Laravel's error reporting hook: a request that fails with a 5xx error or a panic, `r.Report`, `laravel.Report`, and the error a command, a job or a scheduled task ends with |
| `user` | `nwlaravel.Identify` |
| `command` | Laravel's command span, with the exit code |
| `job-attempt` | Laravel's job span on a queue worker. It continues the trace of the request that queued it |
| `scheduled-task` | Laravel's task span, marked by a listener on `schedule.TaskStarting` |
| `cache-event` | Laravel's cache spans: `hit` and `miss` for a read, `write` and `write-failure`, `delete` and `delete-failure` |
| `mail` | Laravel's `mail.send` span. `class` is the mailable's Go type (`mails.Welcome`), taken from the `mail.render` span of the same email. `to` is the number of all recipients, To, CC and BCC together. `subject`, `cc`, `bcc` and `attachments` are empty or 0, because Laravel never exports them |
| `log` | The application's `slog` lines, through `app.LogHandler`. See [Logs](#logs) |

`nightwatch.Sample`, `DontSample` and `AddContext` work inside a request handler.

## Logs

Laravel gives packages every line the application logs. The adapter adds a `slog` handler beside the application's own, so your log channels still get each line. Each line becomes a `log` record with its level, message and attributes. A group becomes a nested object. The record links to the request, command or job that was running, by the span in the context you pass to `slog.InfoContext(r, ...)`. A line logged with a plain `slog.Info` is sent on its own.

The level is, in this order:

1. `NIGHTWATCH_LOG_LEVEL`.
2. The base level of `LOG_LEVEL`. Laravel lets `LOG_LEVEL` list levels per package, such as `info,web=debug`. Nightwatch has one level, so it takes the first part without an `=` (`info`). `warn` becomes `warning`.
3. `info`, which is Laravel's own default.

A `configure` function passed to `Install` can still change it.

Two kinds of line are left out:

- Lines that nightwatch-go itself logs. Its warnings, such as a failed send, would otherwise come back to Omni.
- Laravel's own lines below `warning`: the request line, `query`, `cache hit`, `mail sent`, `command finished` and the like. Omni already has each of them as a record. Laravel's warnings and errors are kept, such as the error line of a failed job attempt.

Your own lines are always kept, at the level you set.

## What is not sent yet

- **`queued-job`.** Laravel starts no span and fires no event when a job is pushed, so there is nothing to translate. A request's `jobs_queued` stays 0. The attempt is still recorded.
- **`notification`.** Laravel starts no span and fires no event when a notification is sent.
- **Redis commands.** They are spans without SQL, so they are not queries.

Smaller gaps:

- **Exceptions have a file and a line only for a panic.** A Go error carries no stack, and Laravel does not pass the place where the handler failed to the reporting hook. Omni shows the span name (`GET /orders/{order}`) in its place. Every exception is sent as unhandled, including one passed to `r.Report`.
- **A failed job attempt that will be retried has no exception.** Laravel reports only the failure that ends the job. The attempt itself is sent as `failed`.
- **Job attempts** always have `attempt` 1 and are never `released`: the span carries neither.
- **Commands** that run for the life of the process (`serve`, `queue:work`, `schedule:work`) have no span in Laravel, so no `command` record. Their requests, jobs and tasks are recorded. A command has no class and no arguments.
- **Mail**: a queued email is rendered where it is queued and sent by a worker, so the worker's `mail` record has no `class`. The memory that joins a render to its send holds the last 1024 mailables. Laravel does not export the subject or any address, so Omni shows neither.
- **Scheduled tasks**: `without_overlapping`, `run_in_background` and `even_in_maintenance_mode` are always false, and a skipped task sends nothing.
- **Cache**: `increment`, `flush` and the many-key calls send nothing, and there is no TTL.
- **Requests**: no response size, no payload capture, no middleware timings and no aborted flag. Laravel does not trace its health route.
- **`Sample`, `DontSample` and `AddContext`** do nothing inside a job, a command or a scheduled task. `Pause` and `Ignore` are not tested with Laravel Go.
