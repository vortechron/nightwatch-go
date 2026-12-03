package laravelgo

import (
	"fmt"
	"log/slog"
	"reflect"
	"strconv"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/web"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	nightwatch "github.com/vortechron/nightwatch-go"
)

func TestLogLevel(t *testing.T) {
	for setting, want := range map[string]string{
		"info,web=debug": "info",
		"web=debug,warn": "warning",
		"debug":          "debug",
		" WARN ":         "warning",
		"error,web=info": "error",
		"critical":       "critical",
		"web=debug":      "info",
		"nonsense":       "info",
		"nonsense,debug": "info",
		"":               "info",
	} {
		if got := logLevel(setting); got != want {
			t.Errorf("LOG_LEVEL=%q: level %q, want %q", setting, got, want)
		}
	}
}

// pcOf returns a program counter inside function, as slog records one.
// runtime.CallersFrames reads a counter as a return address and looks one
// byte back, so the function's entry address itself would name the function
// before it.
func pcOf(function any) uintptr { return reflect.ValueOf(function).Pointer() + 1 }

func TestSkipLine(t *testing.T) {
	ours, laravels, theirs := pcOf(nightwatch.PathIgnored), pcOf(web.Fail), pcOf(TestSkipLine)

	for name, c := range map[string]struct {
		pc    uintptr
		level slog.Level
		skip  bool
	}{
		"nightwatch-go's own warning":      {ours, slog.LevelWarn, true},
		"nightwatch-go's own error":        {ours, slog.LevelError, true},
		"this package's own line":          {theirs, slog.LevelInfo, true},
		"a framework debug line":           {laravels, slog.LevelDebug, true},
		"a framework info line":            {laravels, slog.LevelInfo, true},
		"a framework root package line":    {pcOf(laravel.Report), slog.LevelDebug, true},
		"a framework warning":              {laravels, slog.LevelWarn, false},
		"a framework error":                {laravels, slog.LevelError, false},
		"a line with no program counter":   {0, slog.LevelDebug, false},
		"a line from the standard library": {pcOf(fmt.Sprint), slog.LevelDebug, false},
	} {
		if got := skipLine(c.pc, c.level); got != c.skip {
			t.Errorf("%s: skipped %v, want %v", name, got, c.skip)
		}
	}
}

func TestInModule(t *testing.T) {
	for function, want := range map[string]bool{
		"go%2elaravel%2ecom.(*App).runCommand": true,
		"go.laravel.com/web.Fail":              true,
		"go%2elaravel%2ecomx.Run":              false,
		"go.laravel.comx/web.Fail":             false,
		"go.laravel.com":                       false,
		"example.com/go.laravel.com/web.Fail":  false,
	} {
		if got := inModule(function, laravelModule); got != want {
			t.Errorf("%s: %v, want %v", function, got, want)
		}
	}
}

func TestOwnCode(t *testing.T) {
	for function, want := range map[string]bool{
		"github.com/vortechron/nightwatch-go.(*sender).warn":          true,
		"github.com/vortechron/nightwatch-go/laravelgo.logLevel":      true,
		"github.com/vortechron/nightwatch-go/otellogs.(*Exporter).Do": true,
		"github.com/vortechron/nightwatch-go/laravelgo_test.routes":   false,
		"github.com/vortechron/nightwatch-go_test.TestX":              false,
		"github.com/vortechron/nightwatch-gofoo.Run":                  false,
		"github.com/vortechron/nightwatch-go":                         false,
		"example.com/app.Handler":                                     false,
	} {
		if got := ownCode(function); got != want {
			t.Errorf("%s: %v, want %v", function, got, want)
		}
	}
}

func TestPut(t *testing.T) {
	into := map[string]any{}

	put(into, nil, slog.Int("count", 2))
	put(into, nil, slog.Uint64("small", 5))
	put(into, nil, slog.Any("", "no key"))
	put(into, nil, slog.Group("empty"))
	put(into, nil, slog.Group("", slog.String("inline", "yes")))
	put(into, []string{"web", "req"}, slog.String("id", "r1"))
	put(into, []string{"web"}, slog.Group("user", slog.Bool("admin", true)))
	put(into, nil, slog.Any("struct", struct{ A int }{1}))

	want := map[string]any{
		"count":  int64(2),
		"small":  int64(5),
		"inline": "yes",
		"web": map[string]any{
			"req":  map[string]any{"id": "r1"},
			"user": map[string]any{"admin": true},
		},
		"struct": struct{ A int }{1},
	}

	if !reflect.DeepEqual(into, want) {
		t.Fatalf("attributes: %#v\nwant: %#v", into, want)
	}
}

func TestPlain_AnErrorThatPanicsGivesNoText(t *testing.T) {
	var broken *brokenError

	if got := plain(slog.AnyValue(broken)); got != "" {
		t.Fatalf("a nil pointer behind an error: %q", got)
	}
}

type brokenError struct{ message *string }

func (e *brokenError) Error() string { return *e.message }

func TestHandler_GroupsAndAttributesGiveNestedContext(t *testing.T) {
	var base logHandler

	handler := base.WithAttrs([]slog.Attr{slog.String("app", "shop")}).(logHandler)
	handler = handler.WithGroup("order").(logHandler)
	handler = handler.WithAttrs([]slog.Attr{slog.Int("id", 9)}).(logHandler)
	handler = handler.WithGroup("").(logHandler)

	into := map[string]any{}
	for _, given := range handler.attrs {
		put(into, given.groups, given.attr)
	}

	put(into, handler.groups, slog.String("state", "paid"))

	want := map[string]any{"app": "shop", "order": map[string]any{"id": int64(9), "state": "paid"}}
	if !reflect.DeepEqual(into, want) {
		t.Fatalf("context: %#v", into)
	}
}

func mailSpan(name string, kind trace.SpanKind, status codes.Code, attrs ...attribute.KeyValue) sdktrace.ReadOnlySpan {
	return tracetest.SpanStub{Name: name, SpanKind: kind, Status: sdktrace.Status{Code: status}, Attributes: attrs}.Snapshot()
}

func sendSpan(id string) sdktrace.ReadOnlySpan {
	return mailSpan("mail.send", trace.SpanKindClient, codes.Unset,
		attribute.String("mail.mailer", "ses"), attribute.String("mail.transport", "ses"),
		attribute.String("mail.message.id", id), attribute.Int("mail.recipients", 3))
}

func renderSpan(id, mailable string) sdktrace.ReadOnlySpan {
	return mailSpan("mail.render", trace.SpanKindInternal, codes.Unset,
		attribute.String("mail.mailable", mailable), attribute.String("mail.message.id", id))
}

func attrValues(span sdktrace.ReadOnlySpan) map[string]attribute.Value {
	out := map[string]attribute.Value{}
	for _, kv := range span.Attributes() {
		out[string(kv.Key)] = kv.Value
	}

	return out
}

func TestDescribe_ASendWithoutARenderHasNoClass(t *testing.T) {
	var mails mailables

	got := attrValues(describe([]sdktrace.ReadOnlySpan{sendSpan("queued-elsewhere")}, &mails)[0])

	if got[nightwatch.AttrRecord].AsString() != nightwatch.RecordMail || got[nightwatch.AttrMailClass].AsString() != "" ||
		got[nightwatch.AttrMailMailer].AsString() != "ses" || got[nightwatch.AttrMailTo].AsInt64() != 3 {
		t.Fatalf("a send whose render ran in another process: %v", got)
	}
}

func TestDescribe_ARenderNamesTheNextSendOnce(t *testing.T) {
	var mails mailables

	spans := describe([]sdktrace.ReadOnlySpan{renderSpan("a", "mails.Welcome"), sendSpan("a"), sendSpan("a")}, &mails)

	if attrValues(spans[0])[nightwatch.AttrRecord].AsString() != "" {
		t.Fatal("a render span is not a record")
	}

	if first := attrValues(spans[1])[nightwatch.AttrMailClass].AsString(); first != "mails.Welcome" {
		t.Fatalf("class: %q", first)
	}

	if again := attrValues(spans[2])[nightwatch.AttrMailClass].AsString(); again != "" {
		t.Fatalf("a mailable is forgotten once used: %q", again)
	}
}

func TestMailables_StayBounded(t *testing.T) {
	var mails mailables

	for i := range 3 * maxMailables {
		mails.remember("id-"+strconv.Itoa(i), "mails.M")
	}

	if len(mails.names) != maxMailables {
		t.Fatalf("remembers %d mailables, want %d", len(mails.names), maxMailables)
	}

	if mails.take("id-0") != "" || mails.take("id-"+strconv.Itoa(3*maxMailables-1)) != "mails.M" {
		t.Fatal("the oldest are dropped first")
	}

	mails.remember("", "ignored")

	if mails.take("") != "" {
		t.Fatal("an email with no id is not remembered")
	}
}
