package nightwatch

import "strings"

// A log record sends the attributes the application put on the log line, and
// nothing else. The client never reads context.Context values, and it never
// prints a Go value with %v or %+v. Goravel's own debug log attaches the whole
// request context to a line (request, response, user, owner, trace), which can
// hold headers, bodies and user structs, so those keys are dropped, secret
// looking keys are redacted at any depth, and everything is bounded.
const (
	maxLogValueBytes   = 2048
	maxLogDepth        = 4
	maxLogContextBytes = 32 * 1024
	truncatedMark      = "[truncated]"
)

// dropLogKeys are attributes that hold request or user dumps.
var dropLogKeys = []string{"request", "response", "user", "owner", "trace", "headers", "cookies", "ctx", "context", "root"}

// secretKeyParts mark a key as secret when its lower-case name contains one.
var secretKeyParts = []string{keyPassword, "passwd", "secret", "token", "authorization", "cookie", "apikey", "api_key", "credential", "session"}

// logContext builds the JSON object of the "context" column.
func (t *Translator) logContext(entry LogRecord) map[string]any {
	context := map[string]any{}

	for key, value := range entry.Attributes {
		if !matches(key, dropLogKeys) {
			context[key] = t.safeLogValue(key, value, 0)
		}
	}

	if len(jsonString(context)) > maxLogContextBytes {
		return map[string]any{"_truncated": true}
	}

	return context
}

func (t *Translator) secretKey(key string) bool {
	lower := strings.ToLower(key)

	for _, part := range secretKeyParts {
		if strings.Contains(lower, part) {
			return true
		}
	}

	return matches(key, t.cfg.RedactPayloadFields) || matches(key, t.cfg.RedactHeaders) || matches(key, t.cfg.RedactQuery)
}

func (t *Translator) safeLogValue(key string, value any, depth int) any {
	if t.secretKey(key) {
		return redactedValue
	}

	if depth > maxLogDepth {
		return truncatedMark
	}

	switch typed := value.(type) {
	case map[string]any:
		out := map[string]any{}

		for name, member := range typed {
			if !matches(name, dropLogKeys) {
				out[name] = t.safeLogValue(name, member, depth+1)
			}
		}

		return out
	case []any:
		out := make([]any, 0, len(typed))

		for _, item := range typed {
			out = append(out, t.safeLogValue("", item, depth+1))
		}

		return out
	case string:
		return cutLogValue(typed)
	case bool, int64, float64:
		return typed
	default:
		return ""
	}
}

// cutLogValue shortens long strings so one log line cannot carry a document.
func cutLogValue(text string) string {
	if len(text) > maxLogValueBytes {
		return text[:maxLogValueBytes] + "…"
	}

	return text
}
