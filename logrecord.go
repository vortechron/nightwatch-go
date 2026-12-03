package nightwatch

import (
	"strings"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// LogRecord is one log line in the form the translator reads. It carries no
// OpenTelemetry log type, so this package builds with any version of the
// OpenTelemetry log API. Package otellogs turns OpenTelemetry log records
// into LogRecords; an adapter for another logger (slog) builds them itself.
type LogRecord struct {
	// Time is when the line was written. A zero time means "now".
	Time time.Time
	// TraceID and SpanID link the line to its execution. A zero TraceID
	// sends the line on its own.
	TraceID trace.TraceID
	SpanID  trace.SpanID
	// Level is a PSR-3 level, see PSRLevel.
	Level   string
	Message string
	// Attributes become the "context" column. A value is a bool, an int64, a
	// float64, a string, a []any or a map[string]any of those. Any other type
	// is sent as an empty string: the client never prints a Go value. The
	// translator keeps the map, so do not change it after AddLogs.
	Attributes map[string]any
}

// OpenTelemetry severity numbers where each PSR-3 level starts. They are part
// of the OpenTelemetry log data model and do not change between versions.
const (
	severityInfo   = 9
	severityWarn   = 13
	severityError  = 17
	severityFatal  = 21
	severityFatal4 = 24
)

// PSRLevel returns the PSR-3 level of a log line: text when it already names
// one (any case), else the level of the OpenTelemetry severity number.
func PSRLevel(text string, severity int) string {
	if text = strings.ToLower(text); text != "" {
		for _, level := range logLevels {
			if text == level {
				return text
			}
		}
	}

	switch {
	case severity >= severityFatal4:
		return "emergency"
	case severity >= severityFatal:
		return "critical"
	case severity >= severityError:
		return "error"
	case severity >= severityWarn:
		return "warning"
	case severity >= severityInfo:
		return "info"
	default:
		return "debug"
	}
}

// logRecord turns a log line into a Nightwatch log record.
func (t *Translator) logRecord(entry LogRecord, x execInfo) Record {
	at := entry.Time
	if at.IsZero() {
		at = t.now()
	}

	record := t.childHead(RecordLog, at, "", x)
	delete(record, "_group")

	record["level"] = entry.Level
	record["message"] = Text(SanitizeUTF8(entry.Message))
	record["context"] = jsonString(t.logContext(entry))
	record["extra"] = "{}"

	return record
}
