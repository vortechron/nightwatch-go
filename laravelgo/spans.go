package laravelgo

import (
	"sync"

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

// maxMailables is how many rendered mailables the exporter remembers.
const maxMailables = 1024

// mailables remembers the mailable of each email between its mail.render span
// and its mail.send span, because only the render span names the mailable.
// The batch processor exports spans in the order they ended, and a render ends
// before its send starts, so the name is in memory when the send arrives. A
// render that is never sent (it failed, or a queue worker sends it later) is
// dropped when newer ones push it out.
type mailables struct {
	mu    sync.Mutex
	names map[string]string
	ring  [maxMailables]string
	next  int
}

func (m *mailables) remember(id, mailable string) {
	if id == "" {
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if m.names == nil {
		m.names = make(map[string]string)
	}

	delete(m.names, m.ring[m.next])
	m.ring[m.next] = id
	m.names[id] = mailable
	m.next = (m.next + 1) % len(m.ring)
}

// take returns the mailable remembered for the email, and forgets it.
func (m *mailables) take(id string) string {
	m.mu.Lock()
	defer m.mu.Unlock()

	mailable := m.names[id]
	delete(m.names, id)

	return mailable
}

// describe adds the attributes the translator reads to the spans whose kind
// Laravel tells with OpenTelemetry's own names. A request, a query and an
// outgoing request already carry what the translator reads.
func describe(spans []sdktrace.ReadOnlySpan, mails *mailables) []sdktrace.ReadOnlySpan {
	out := make([]sdktrace.ReadOnlySpan, len(spans))

	for i, span := range spans {
		out[i] = span

		if extra := describeSpan(span, mails); len(extra) > 0 {
			out[i] = described{span, append(span.Attributes(), extra...)}
		}
	}

	return out
}

func describeSpan(span sdktrace.ReadOnlySpan, mails *mailables) []attribute.KeyValue {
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
	case attrs.HasValue("mail.mailable"):
		mails.remember(text("mail.message.id"), text("mail.mailable"))

		return nil
	case attrs.HasValue("mail.mailer") && span.SpanKind() == trace.SpanKindClient:
		recipients, _ := attrs.Value("mail.recipients")

		// Laravel keeps subjects and addresses out of its spans, so only the
		// count of all recipients is known, and it goes in "to".
		return []attribute.KeyValue{
			attribute.String(nightwatch.AttrRecord, nightwatch.RecordMail),
			attribute.String(nightwatch.AttrMailMailer, text("mail.mailer")),
			attribute.String(nightwatch.AttrMailClass, mails.take(text("mail.message.id"))),
			attribute.Int64(nightwatch.AttrMailTo, recipients.AsInt64()),
			attribute.Int64(nightwatch.AttrMailCc, 0),
			attribute.Int64(nightwatch.AttrMailBcc, 0),
			attribute.Int64(nightwatch.AttrMailAttachments, 0),
		}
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
