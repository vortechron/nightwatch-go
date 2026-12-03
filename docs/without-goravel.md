# Without Goravel

## Introduction

The root package `nightwatch` does not import Goravel. Any Go program can send Nightwatch records by registering the client's exporters with OpenTelemetry and using the instrumentation helpers.

## Wiring the client

`nightwatch.NewFromEnv` reads the `NIGHTWATCH_*` variables from the process environment. `Start` launches the sender. Register `SpanExporter` and the log exporter of package `otellogs` with your OpenTelemetry providers, and set the tracer provider globally, because the helpers use `otel.GetTracerProvider()`:

```go
client := nightwatch.NewFromEnv()
client.Start()

tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(client.SpanExporter()))
otel.SetTracerProvider(tp)
lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(otellogs.NewExporter(client.Translator()))))

defer func() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = tp.Shutdown(ctx)
	_ = lp.Shutdown(ctx)
	_ = client.Shutdown(ctx)
}()
```

Shut the OpenTelemetry providers down first, so they hand their last spans to the client, then shut the client down. `Shutdown` is safe to call twice. To change settings, build the config yourself:

```go
hostname, _ := os.Hostname()
cfg := nightwatch.ConfigFromEnv(os.Getenv, hostname)
cfg.RequestSampleRate = 0.1
cfg.IgnorePaths = append(cfg.IgnorePaths, "/build/**", "/favicon.ico")

return nightwatch.New(cfg)
```

Package `github.com/vortechron/nightwatch-go/otellogs` is the only package that imports the OpenTelemetry log API. It needs `go.opentelemetry.io/otel/log` v0.20. A program on a newer log API (v1.47 removed `log.Value`) leaves it out and hands log lines to `client.AddLogs` as `nightwatch.LogRecord` values:

```go
client.AddLogs([]nightwatch.LogRecord{{
	Time:       time.Now(),
	TraceID:    span.SpanContext().TraceID(),
	SpanID:     span.SpanContext().SpanID(),
	Level:      "warning",
	Message:    "disk almost full",
	Attributes: map[string]any{"disk": "/data", "free_mb": int64(120)},
}})
```

`Level` is a PSR-3 level (`nightwatch.PSRLevel` maps an OpenTelemetry severity). An attribute value is a `bool`, an `int64`, a `float64`, a `string`, a `[]any` or a `map[string]any` of those.

A request record needs a server span with the standard `http.request.method` attribute, plus `http.route`, `url.path` and `http.response.status_code`. A query record needs a client span with `db.query.text`.

## Instrumentation helpers

Each helper starts a span and returns a context and an end function. Pass the context to the work inside, then call the end function.

```go
ctx, end := nightwatch.StartCommand(ctx, nightwatch.CommandInfo{Name: "reports:send", Line: "reports:send --daily"})
err := sendReports(ctx)
exitCode := 0
if err != nil {
	exitCode = 1
}
end(exitCode, err)
```

```go
ctx, end := nightwatch.StartScheduledTask(ctx, nightwatch.TaskInfo{Name: "prune", Cron: "0 * * * *", Timezone: "UTC"})
err := prune(ctx)
if err != nil {
	end(nightwatch.TaskFailed, err)
	return
}
end(nightwatch.TaskProcessed, nil)
```

To carry a trace into a queued job, start a dispatch span, encode the envelope and send it with the job. The worker decodes it and starts the attempt:

```go
ctx, end := nightwatch.StartJobDispatch(ctx, nightwatch.JobInfo{Name: "SendInvoice", Connection: "redis", Queue: "default"})
envelope := nightwatch.EncodeJobEnvelope(ctx, "redis", "default", false)
end(nil)
```

```go
env, _ := nightwatch.DecodeJobEnvelope(envelope)
ctx, end := nightwatch.StartJobAttempt(ctx, env, nightwatch.JobInfo{Name: "SendInvoice", Connection: "redis", Queue: "default"}, 1)
end(handle(ctx))
```

An empty envelope is fine: the attempt then starts its own trace.

The child helpers work the same way:

```go
_, end := nightwatch.StartCache(ctx, "redis", "user:7")
end(nightwatch.CacheHit, 0, nil)
```

```go
_, end := nightwatch.StartMail(ctx, nightwatch.MailInfo{Mailer: "smtp", Class: "WelcomeMail", Subject: "Welcome", To: 1})
end(nil)
```

The cache event types are `nightwatch.CacheHit`, `CacheMiss`, `CacheWrite`, `CacheWriteFailure`, `CacheDelete` and `CacheDeleteFailure`. The task statuses are `nightwatch.TaskProcessed`, `TaskFailed` and `TaskSkipped`.

## Executions, sampling and context

The roots (`StartCommand`, `StartScheduledTask`, `StartJobAttempt`) return a context that is marked active. For a request you start yourself, mark the request's context with `nightwatch.MarkActive` while the request span is the current span. `nightwatch.Sample`, `DontSample`, `AddContext`, `Pause`, `Resume` and `Ignore` then work on that execution. See [Filtering](filtering) and [Context](context).

## Filters, redaction and query locations

The filter, redaction and rate limit callbacks (`RejectQueries`, `RedactRequests`, `OnIngesting` and the rest) are methods of the client, the same as with Goravel. They are shared with `client.Translator()`.

To fill the file and line of query records, add `nightwatch.QueryCallerProcessor` to your tracer provider with the tracer name (instrumentation scope) of your database instrumentation:

```go
tp := sdktrace.NewTracerProvider(
	sdktrace.WithSpanProcessor(nightwatch.QueryCallerProcessor("github.com/XSAM/otelsql")),
	sdktrace.WithBatcher(client.SpanExporter()),
)
```

## Your own spans

To make a record from a span you start yourself, set `nightwatch.AttrRecord` to one of the record types and fill the matching `nightwatch.Attr*` attributes. The helpers above are the reference for which attributes each record reads.

## Statistics

`client.Stats()` returns the records still pending, the records dropped, the records an `OnIngesting` listener refused and the translator's counters (`TracesEvicted`, `SpansDropped`, `OwnersEvicted`, `LateChildren`).

```go
s := client.Stats()

return s.Pending, s.Dropped
```
