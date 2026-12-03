// Package otellogs feeds OpenTelemetry log records to a Nightwatch
// translator.
//
// It is the only package of this module that imports the OpenTelemetry log
// API (go.opentelemetry.io/otel/log and its SDK). That API changed its types
// between v0.20 and v1.47, and one program can hold only one version. Keeping
// it here lets package nightwatch build next to either: a Goravel application
// (v0.20) imports this package, a Laravel Go application (v1.47) does not.
package otellogs

import (
	"context"
	"sync/atomic"
	"time"

	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"

	nightwatch "github.com/vortechron/nightwatch-go"
)

// NewExporter returns an OpenTelemetry log exporter that feeds the
// translator. Hand it to a LoggerProvider (Goravel: a "custom" exporter).
func NewExporter(translator *nightwatch.Translator) sdklog.Exporter {
	return &exporter{translator: translator}
}

type exporter struct {
	translator *nightwatch.Translator
	down       atomic.Bool
}

func (e *exporter) Export(ctx context.Context, records []sdklog.Record) error {
	if e.down.Load() {
		return nightwatch.ErrExporterShutdown
	}

	if err := ctx.Err(); err != nil {
		return err //nolint:wrapcheck // plain context error
	}

	converted := make([]nightwatch.LogRecord, 0, len(records))
	for _, record := range records {
		converted = append(converted, convert(record))
	}

	e.translator.AddLogs(converted)

	return nil
}

// Shutdown drains like the span exporter does.
func (e *exporter) Shutdown(ctx context.Context) error {
	e.down.Store(true)
	e.translator.Drain()

	return ctx.Err() //nolint:wrapcheck // plain context error
}

// ForceFlush sends the executions that wait out their grace period, so a
// flush request moves finished work along.
func (e *exporter) ForceFlush(ctx context.Context) error {
	e.translator.FlushPending()

	return ctx.Err() //nolint:wrapcheck // plain context error
}

// convert copies everything the translator reads out of the record, so the
// SDK may reuse the record afterwards.
func convert(record sdklog.Record) nightwatch.LogRecord {
	attributes := make(map[string]any, record.AttributesLen())

	record.WalkAttributes(func(kv otellog.KeyValue) bool {
		attributes[kv.Key] = plain(kv.Value)

		return true
	})

	return nightwatch.LogRecord{
		Time:       recordTime(record),
		TraceID:    record.TraceID(),
		SpanID:     record.SpanID(),
		Level:      nightwatch.PSRLevel(record.SeverityText(), int(record.Severity())),
		Message:    record.Body().String(),
		Attributes: attributes,
	}
}

// recordTime is the time of the log line. Some emitters only set the observed
// time. With neither, the zero time tells the translator to use "now".
func recordTime(record sdklog.Record) time.Time {
	if at := record.Timestamp(); !at.IsZero() {
		return at
	}

	return record.ObservedTimestamp()
}

func plain(value otellog.Value) any {
	switch value.Kind() {
	case otellog.KindBool:
		return value.AsBool()
	case otellog.KindFloat64:
		return value.AsFloat64()
	case otellog.KindInt64:
		return value.AsInt64()
	case otellog.KindSlice:
		items := value.AsSlice()
		out := make([]any, 0, len(items))

		for _, item := range items {
			out = append(out, plain(item))
		}

		return out
	case otellog.KindMap:
		out := map[string]any{}
		for _, kv := range value.AsMap() {
			out[kv.Key] = plain(kv.Value)
		}

		return out
	case otellog.KindEmpty:
		return ""
	default:
		return value.String()
	}
}
