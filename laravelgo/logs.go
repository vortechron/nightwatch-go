package laravelgo

import (
	"context"
	"log/slog"
	"math"
	"runtime"
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"

	nightwatch "github.com/vortechron/nightwatch-go"
)

const (
	ownModule     = "github.com/vortechron/nightwatch-go"
	laravelModule = "go.laravel.com"

	// slogToSeverity moves a slog level to the OpenTelemetry severity number
	// that PSRLevel reads: Debug (-4) is 5, Info (0) is 9, Warn (4) is 13 and
	// Error (8) is 17.
	slogToSeverity = 9
)

// logLevel returns the level of Laravel's LOG_LEVEL for Nightwatch. Laravel
// accepts per-package levels such as "info,web=debug", which Nightwatch cannot
// read, so only the base level counts. Laravel's own default, info, applies
// when the setting is empty or names no level.
func logLevel(setting string) string {
	for part := range strings.SplitSeq(setting, ",") {
		if strings.Contains(part, "=") {
			continue
		}

		level := strings.ToLower(strings.TrimSpace(part))
		if level == "warn" {
			level = "warning"
		}

		if nightwatch.PSRLevel(level, 0) == level {
			return level
		}

		break
	}

	return "info"
}

// logSink is what every handler made from one logHandler shares.
type logSink struct {
	client *nightwatch.Client
	cfg    nightwatch.Config
}

// groupedAttr is an attribute given to WithAttrs, with the groups open then.
type groupedAttr struct {
	groups []string
	attr   slog.Attr
}

// logHandler sends the application's log lines to Nightwatch. Laravel hands it
// every line through app.LogHandler.
type logHandler struct {
	sink   *logSink
	groups []string
	attrs  []groupedAttr
}

func newLogHandler(client *nightwatch.Client) logHandler {
	return logHandler{sink: &logSink{client: client, cfg: client.Config()}}
}

func (h logHandler) Enabled(_ context.Context, level slog.Level) bool {
	return h.sink.cfg.LogAllowed(psrLevel(level))
}

func (h logHandler) Handle(ctx context.Context, record slog.Record) error {
	level := psrLevel(record.Level)
	if !h.sink.cfg.LogAllowed(level) || skipLine(record.PC, record.Level) {
		return nil
	}

	attrs := map[string]any{}
	for _, given := range h.attrs {
		put(attrs, given.groups, given.attr)
	}

	record.Attrs(func(attr slog.Attr) bool {
		put(attrs, h.groups, attr)

		return true
	})

	span := trace.SpanContextFromContext(ctx)
	h.sink.client.AddLogs([]nightwatch.LogRecord{{
		Time:       record.Time,
		TraceID:    span.TraceID(),
		SpanID:     span.SpanID(),
		Level:      level,
		Message:    record.Message,
		Attributes: attrs,
	}})

	return nil
}

func (h logHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	kept := h.attrs[:len(h.attrs):len(h.attrs)]
	for _, attr := range attrs {
		kept = append(kept, groupedAttr{h.groups, attr})
	}

	h.attrs = kept

	return h
}

func (h logHandler) WithGroup(name string) slog.Handler {
	if name != "" {
		h.groups = append(h.groups[:len(h.groups):len(h.groups)], name)
	}

	return h
}

func psrLevel(level slog.Level) string {
	return nightwatch.PSRLevel("", int(level)+slogToSeverity)
}

// skipLine reports whether a line is left out because of who logged it: the
// sender of this package (its warnings would loop back into Omni), or
// Laravel's own lines below a warning, which Omni already has as records
// (requests, queries, cache calls, mail ...). Laravel's warnings and errors,
// such as a failed job attempt, are kept. A line with no program counter is
// kept.
func skipLine(pc uintptr, level slog.Level) bool {
	if pc == 0 {
		return false
	}

	frame, _ := runtime.CallersFrames([]uintptr{pc}).Next()

	return ownCode(frame.Function) || (level < slog.LevelWarn && inModule(frame.Function, laravelModule))
}

// ownCode reports whether a function belongs to nightwatch-go. An external
// test package (laravelgo_test) is the application's code, not ours.
func ownCode(function string) bool {
	if !inModule(function, ownModule) {
		return false
	}

	pkg, _, _ := strings.Cut(function[strings.LastIndex(function, "/")+1:], ".")

	return !strings.HasSuffix(pkg, "_test")
}

// inModule reports whether a function belongs to the module: one of its
// packages (go.laravel.com/web.Fail) or its root package. Go escapes the dots
// in the last element of a package path in function names, so the root
// package of go.laravel.com shows as go%2elaravel%2ecom.Report.
func inModule(function, module string) bool {
	if strings.HasPrefix(function, module+"/") {
		return true
	}

	last := strings.LastIndex(module, "/") + 1

	return strings.HasPrefix(function, module[:last]+strings.ReplaceAll(module[last:], ".", "%2e")+".")
}

// put adds an attribute below the groups, as slog's own handlers do: a group
// becomes a nested map, a group with no attributes and an attribute with no
// key are dropped, and a group with no key adds its attributes to the
// enclosing group.
func put(into map[string]any, groups []string, attr slog.Attr) {
	value := attr.Value.Resolve()

	if value.Kind() == slog.KindGroup {
		if attr.Key != "" {
			groups = append(groups[:len(groups):len(groups)], attr.Key)
		}

		for _, member := range value.Group() {
			put(into, groups, member)
		}

		return
	}

	if attr.Key == "" {
		return
	}

	for _, group := range groups {
		inner, ok := into[group].(map[string]any)
		if !ok {
			inner = map[string]any{}
			into[group] = inner
		}

		into = inner
	}

	into[attr.Key] = plain(value)
}

// plain turns a resolved slog value into one the translator reads: a bool, an
// int64, a float64 or a string. Any other value is passed on as it is, and
// the translator sends it as an empty string: the client never prints a Go
// value.
func plain(value slog.Value) any {
	switch value.Kind() {
	case slog.KindUint64:
		if number := value.Uint64(); number <= math.MaxInt64 {
			return int64(number)
		}

		return float64(value.Uint64())
	case slog.KindTime:
		return value.Time().Format(time.RFC3339Nano)
	case slog.KindDuration:
		return value.Duration().String()
	case slog.KindAny:
		if err, ok := value.Any().(error); ok {
			return errorText(err)
		}

		return value.Any()
	default:
		return value.Any()
	}
}

// errorText returns an error's message, or "" when Error panics, as it does
// on a nil pointer behind an error value. A log line must not stop the
// program.
func errorText(err error) (text string) {
	defer func() { _ = recover() }()

	return err.Error()
}
