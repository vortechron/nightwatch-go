package laravelgo

import (
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	nightwatch "github.com/vortechron/nightwatch-go"
)

// described is a span with the Nightwatch attributes added to its own.
type described struct {
	sdktrace.ReadOnlySpan

	attributes []attribute.KeyValue
}

func (d described) Attributes() []attribute.KeyValue { return d.attributes }

// describe adds the attributes the translator reads to the spans whose kind
// Laravel tells with OpenTelemetry's own names. A request, a query and an
// outgoing request already carry what the translator reads.
func describe(spans []sdktrace.ReadOnlySpan) []sdktrace.ReadOnlySpan {
	out := make([]sdktrace.ReadOnlySpan, len(spans))

	for i, span := range spans {
		out[i] = span

		if extra := describeSpan(span); len(extra) > 0 {
			out[i] = described{span, append(span.Attributes(), extra...)}
		}
	}

	return out
}

func describeSpan(span sdktrace.ReadOnlySpan) []attribute.KeyValue {
	attrs := attribute.NewSet(span.Attributes()...)
	text := func(key string) string {
		value, _ := attrs.Value(attribute.Key(key))

		return value.AsString()
	}

	switch {
	case attrs.HasValue("messaging.message.id") && span.SpanKind() == trace.SpanKindConsumer:
		return []attribute.KeyValue{
			attribute.String(nightwatch.AttrRecord, nightwatch.RecordJobAttempt),
			attribute.String(nightwatch.AttrJobID, text("messaging.message.id")),
			attribute.String(nightwatch.AttrJobName, span.Name()),
			attribute.String(nightwatch.AttrJobConnection, text("messaging.system")),
			attribute.String(nightwatch.AttrJobQueue, text("messaging.destination.name")),
		}
	case attrs.HasValue("process.exit.code"):
		code, _ := attrs.Value("process.exit.code")

		return []attribute.KeyValue{
			attribute.String(nightwatch.AttrRecord, nightwatch.RecordCommand),
			attribute.String(nightwatch.AttrCommandName, span.Name()),
			attribute.Int64(nightwatch.AttrCommandExitCode, code.AsInt64()),
		}
	case attrs.HasValue("cache.key"):
		return cacheEvent(span, attrs, text)
	case attrs.HasValue("db.query.text"):
		// Laravel names no connection on a query span. The database system
		// keeps queries on different databases apart in Omni.
		return []attribute.KeyValue{attribute.String("db.client.connection.pool.name", text("db.system.name"))}
	default:
		return nil
	}
}

// cacheOutcomes maps a Laravel cache span to the Nightwatch event type when
// it worked and when it failed. Laravel records no event for the operations
// left out (increment, flush), and neither does this package.
var cacheOutcomes = map[string][2]string{
	"cache.put":    {nightwatch.CacheWrite, nightwatch.CacheWriteFailure},
	"cache.remove": {nightwatch.CacheDelete, nightwatch.CacheDeleteFailure},
}

func cacheEvent(span sdktrace.ReadOnlySpan, attrs attribute.Set, text func(string) string) []attribute.KeyValue {
	var kind string

	if hit, read := attrs.Value("cache.hit"); read {
		kind = nightwatch.CacheMiss
		if hit.AsBool() {
			kind = nightwatch.CacheHit
		}
	} else if outcome, known := cacheOutcomes[span.Name()]; known {
		kind = outcome[0]
		if span.Status().Code == codes.Error {
			kind = outcome[1]
		}
	}

	if kind == "" {
		return nil
	}

	return []attribute.KeyValue{
		attribute.String(nightwatch.AttrRecord, nightwatch.RecordCacheEvent),
		attribute.String(nightwatch.AttrCacheStore, text("cache.store")),
		attribute.String(nightwatch.AttrCacheKey, text("cache.key")),
		attribute.String(nightwatch.AttrCacheType, kind),
	}
}
