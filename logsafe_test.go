package nightwatch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/trace"
)

func emitWith(h *harness, attrs map[string]any) Record {
	h.tr.AddLogs([]LogRecord{{Level: "info", Message: "hello", Attributes: attrs}})

	logs := h.sink.ofType("log")

	return logs[len(logs)-1]
}

func contextOf(t *testing.T, record Record) map[string]any {
	t.Helper()
	var decoded map[string]any
	if err := json.Unmarshal([]byte(record["context"].(string)), &decoded); err != nil {
		t.Fatal(err)
	}

	return decoded
}

func TestLogContext_NeverCarriesRequestDumpsOrSecrets(t *testing.T) {
	h := newHarness(t, nil)
	record := emitWith(h, map[string]any{
		"request":       map[string]any{"Authorization": "Bearer topsecret", "body": "password=hunter2"},
		"response":      map[string]any{"set-cookie": "sid=abc"},
		"user":          "{ID:7 Email:a@b.c Password:hash}",
		"owner":         "struct dump",
		"trace":         map[string]any{"root": "frames"},
		"headers":       map[string]any{"cookie": "sid=abc"},
		"password":      "hunter2",
		"DB_PASSWORD":   "hunter2",
		"api_token":     "tok-9876",
		"Authorization": "Bearer x",
		"form": map[string]any{
			"name": "Ada", "password_confirmation": "p",
			"deep": map[string]any{"client_secret": "s", "ok": "fine"},
		},
		"task":  "reindex",
		"count": int64(3),
		"tags":  []any{"a", true, 1.5, struct{ Secret string }{"go-value"}},
	})

	raw := record["context"].(string)
	for _, secret := range []string{"topsecret", "hunter2", "sid=abc", "a@b.c", "struct dump", "frames", "tok-9876", `"Bearer x"`} {
		if strings.Contains(raw, secret) {
			t.Fatalf("context leaks %q: %s", secret, raw)
		}
	}

	got := contextOf(t, record)
	for _, dropped := range []string{"request", "response", "user", "owner", "trace", "headers"} {
		if _, present := got[dropped]; present {
			t.Errorf("%q must be dropped, it can hold the request context", dropped)
		}
	}
	if got["password"] != "[redacted]" || got["DB_PASSWORD"] != "[redacted]" || got["api_token"] != "[redacted]" || got["Authorization"] != "[redacted]" {
		t.Fatalf("secret looking keys must be redacted: %v", got)
	}
	form := got["form"].(map[string]any)
	deep := form["deep"].(map[string]any)
	if form["name"] != "Ada" || form["password_confirmation"] != "[redacted]" || deep["client_secret"] != "[redacted]" || deep["ok"] != "fine" {
		t.Fatalf("nested values: %v", form)
	}
	if got["task"] != "reindex" || got["count"] != float64(3) {
		t.Fatalf("ordinary values stay: %v", got)
	}
	tags := got["tags"].([]any)
	if len(tags) != 4 || tags[0] != "a" || tags[1] != true || tags[2] != 1.5 || tags[3] != "" {
		t.Fatalf("list values stay, a Go value is never printed: %v", tags)
	}
}

func TestLogContext_IsBounded(t *testing.T) {
	h := newHarness(t, nil)

	big := strings.Repeat("x", maxLogValueBytes*3)
	record := emitWith(h, map[string]any{"blob": big, "small": "ok"})
	got := contextOf(t, record)
	if len(got["blob"].(string)) > maxLogValueBytes+len("…") || got["small"] != "ok" {
		t.Fatalf("long values are cut: %d", len(got["blob"].(string)))
	}

	deep := map[string]any{"leaf": "v"}
	for i := 0; i < 10; i++ {
		deep = map[string]any{"n": deep}
	}
	record = emitWith(h, map[string]any{"deep": deep})
	if strings.Contains(record["context"].(string), `"leaf"`) {
		t.Fatalf("deep nesting must be cut: %s", record["context"])
	}
}

type ctxKey struct{}

func TestRecords_NeverCopyContextValues(t *testing.T) {
	h := newHarness(t, nil)
	useHarness(t, h)
	ctx := context.WithValue(context.Background(), ctxKey{}, "ctx-secret-value")

	h.request(ctx, 500, func(c context.Context, _ trace.Span) {
		h.log(c, "error", "failed")
		ReportError(c, errTest("boom"))
	})

	for _, record := range h.sink.all() {
		raw, _ := json.Marshal(record)
		if strings.Contains(string(raw), "ctx-secret-value") {
			t.Fatalf("%s record carries a context value: %s", record.Type(), raw)
		}
	}
}

func TestPSRLevel_TextWinsThenSeverityNumber(t *testing.T) {
	cases := []struct {
		text     string
		severity int
		want     string
	}{
		{"NOTICE", 9, "notice"},
		{"verbose", 9, "info"},
		{"", 0, "debug"},
		{"", 8, "debug"},
		{"", 9, "info"},
		{"", 13, "warning"},
		{"", 17, "error"},
		{"", 21, "critical"},
		{"", 24, "emergency"},
	}
	for _, c := range cases {
		if got := PSRLevel(c.text, c.severity); got != c.want {
			t.Errorf("PSRLevel(%q, %d) = %q, want %q", c.text, c.severity, got, c.want)
		}
	}
}
