# Upgrade Guide

## Upgrading to the release with the Laravel Go adapter

### The log exporter moved to package `otellogs`

Likelihood of impact: low. Only applications that wire the client by hand are affected. A Goravel application that uses `nwgoravel.NightwatchServiceProvider` changes nothing.

The root package `nightwatch` no longer imports the OpenTelemetry log API. Laravel Go needs `go.opentelemetry.io/otel/log` v1.47, which removed `log.Value` and `log.KeyValue`; Goravel needs v0.20. The log exporter now lives in `github.com/vortechron/nightwatch-go/otellogs`, which only programs on the v0.20 API import.

```go
// Before
lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(client.LogExporter())))

// After
lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewBatchProcessor(otellogs.NewExporter(client.Translator()))))
```

`Translator.LogExporter()` is gone the same way. `Translator.AddLogs` takes `[]nightwatch.LogRecord` in place of `[]sdklog.Record`; see [Without Goravel](without-goravel) for the fields.
