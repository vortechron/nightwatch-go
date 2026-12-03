package otellogs_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	nightwatch "github.com/vortechron/nightwatch-go"
	"github.com/vortechron/nightwatch-go/otellogs"
)

type sink struct {
	mu      sync.Mutex
	records []nightwatch.Record
}

func (s *sink) Enqueue(records []nightwatch.Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records = append(s.records, records...)
}

func (s *sink) ofType(kind string) []nightwatch.Record {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []nightwatch.Record
	for _, record := range s.records {
		if record.Type() == kind {
			out = append(out, record)
		}
	}

	return out
}

func newTranslator(grace time.Duration) (*nightwatch.Translator, *sink) {
	cfg := nightwatch.ConfigFromEnv(func(key string) string {
		return map[string]string{"NIGHTWATCH_TOKEN": "t", "NIGHTWATCH_LOG_LEVEL": "debug"}[key]
	}, "host")
	cfg.TraceMaxWait = time.Hour
	cfg.RootGrace = grace
	out := &sink{}

	return nightwatch.NewTranslator(cfg, out), out
}

func contextOf(t *testing.T, record nightwatch.Record) map[string]any {
	t.Helper()

	var decoded map[string]any
	if err := json.Unmarshal([]byte(record["context"].(string)), &decoded); err != nil {
		t.Fatal(err)
	}

	return decoded
}

func TestExporter_TurnsEveryValueKindIntoALogRecord(t *testing.T) {
	tr, out := newTranslator(0)
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(otellogs.NewExporter(tr))))
	t.Cleanup(func() { _ = lp.Shutdown(context.Background()) })

	at := time.Unix(1_700_000_000, 0)

	var record otellog.Record
	record.SetTimestamp(at)
	record.SetSeverity(otellog.SeverityWarn)
	record.SetBody(otellog.StringValue("disk almost full"))
	record.AddAttributes(
		otellog.String("task", "reindex"),
		otellog.Int("count", 3),
		otellog.Float64("ratio", 0.5),
		otellog.Bool("ok", true),
		otellog.Bytes("raw", []byte("ab")),
		otellog.Empty("nothing"),
		otellog.Slice("list", otellog.StringValue("a"), otellog.Int64Value(2)),
		otellog.Map("form", otellog.String("name", "Ada"), otellog.String("password", "p")),
	)
	lp.Logger("test").Emit(context.Background(), record)

	logs := out.ofType("log")
	if len(logs) != 1 {
		t.Fatalf("want one log record, got %d", len(logs))
	}

	if logs[0]["level"] != "warning" || logs[0]["message"] != "disk almost full" || logs[0]["timestamp"] != float64(at.Unix()) {
		t.Fatalf("head: %v", logs[0])
	}

	got := contextOf(t, logs[0])
	list, form := got["list"].([]any), got["form"].(map[string]any)

	if got["task"] != "reindex" || got["count"] != float64(3) || got["ratio"] != 0.5 || got["ok"] != true || got["nothing"] != "" {
		t.Fatalf("scalars: %v", got)
	}

	if raw, ok := got["raw"].(string); !ok || raw == "" {
		t.Fatalf("bytes are sent as text: %v", got["raw"])
	}

	if len(list) != 2 || list[0] != "a" || list[1] != float64(2) || form["name"] != "Ada" || form["password"] != "[redacted]" {
		t.Fatalf("nested: %v", got)
	}
}

func TestExporter_LevelAndTimeFallbacks(t *testing.T) {
	tr, out := newTranslator(0)
	exporter := otellogs.NewExporter(tr)
	observed := time.Unix(1_600_000_000, 0)

	var named, seen, bare sdklog.Record
	named.SetSeverityText("NOTICE")
	named.SetTimestamp(observed)
	named.SetBody(otellog.StringValue("named"))
	seen.SetObservedTimestamp(observed)
	seen.SetSeverity(otellog.SeverityFatal4)
	seen.SetBody(otellog.StringValue("observed"))
	bare.SetBody(otellog.StringValue("bare"))

	if err := exporter.Export(context.Background(), []sdklog.Record{named, seen, bare}); err != nil {
		t.Fatal(err)
	}

	logs := out.ofType("log")
	if len(logs) != 3 {
		t.Fatalf("want three logs, got %d", len(logs))
	}

	if logs[0]["level"] != "notice" || logs[1]["level"] != "emergency" || logs[2]["level"] != "debug" {
		t.Fatalf("levels: %v %v %v", logs[0]["level"], logs[1]["level"], logs[2]["level"])
	}

	if logs[1]["timestamp"] != float64(observed.Unix()) {
		t.Fatalf("the observed time is used when the timestamp is missing: %v", logs[1]["timestamp"])
	}

	if stamp := logs[2]["timestamp"].(float64); stamp < 1e9 {
		t.Fatalf("a record with no time gets the time of arrival: %v", stamp)
	}
}

func TestExporter_LinksALogToItsRequest(t *testing.T) {
	tr, out := newTranslator(0)
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(tr.SpanExporter()))
	lp := sdklog.NewLoggerProvider(sdklog.WithProcessor(sdklog.NewSimpleProcessor(otellogs.NewExporter(tr))))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()); _ = lp.Shutdown(context.Background()) })

	ctx, span := tp.Tracer("test").Start(context.Background(), "GET /", trace.WithSpanKind(trace.SpanKindServer))
	span.SetAttributes(attribute.String("http.request.method", "GET"))

	var record otellog.Record
	record.SetSeverity(otellog.SeverityInfo)
	record.SetBody(otellog.StringValue("inside"))
	lp.Logger("test").Emit(ctx, record)
	span.End()

	requests, logs := out.ofType("request"), out.ofType("log")
	if len(requests) != 1 || len(logs) != 1 {
		t.Fatalf("want one request and one log, got %d and %d", len(requests), len(logs))
	}

	if logs[0]["execution_id"] != requests[0]["trace_id"] || requests[0]["logs"] != 1 {
		t.Fatalf("the log must belong to the request: %v / %v", logs[0], requests[0])
	}
}

func TestExporter_HonoursContextFlushAndShutdown(t *testing.T) {
	tr, out := newTranslator(time.Hour)
	exporter := otellogs.NewExporter(tr)
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(tr.SpanExporter()))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	if err := exporter.Export(cancelled, nil); err == nil {
		t.Fatal("a cancelled context must be an error")
	}

	_, span := tp.Tracer("test").Start(context.Background(), "GET /", trace.WithSpanKind(trace.SpanKindServer))
	span.SetAttributes(attribute.String("http.request.method", "GET"))
	span.End()

	if len(out.ofType("request")) != 0 {
		t.Fatal("the request waits out its grace period")
	}

	if err := exporter.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(out.ofType("request")) != 1 {
		t.Fatal("ForceFlush must send finished executions")
	}

	if err := exporter.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}

	if err := exporter.Export(context.Background(), nil); err == nil {
		t.Fatal("exporting after shutdown must fail")
	}
}
