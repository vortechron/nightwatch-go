package laravelgo_test

import (
	"encoding/json"
	"testing"
)

// logContext decodes the "context" column of a log record.
func logContext(t *testing.T, record map[string]any) map[string]any {
	t.Helper()

	var context map[string]any
	if err := json.Unmarshal([]byte(record["context"].(string)), &context); err != nil {
		t.Fatal(err)
	}

	return context
}

func logWith(in *ingest, message string) map[string]any {
	for _, record := range in.ofType("log") {
		if record["message"] == message {
			return record
		}
	}

	return nil
}

func TestLog_AHandlerLineArrivesLinkedToItsRequest(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/logged").AssertOK()

	in := a.sent(t)
	request, line := one(t, in, "request"), logWith(in, "order shipped")

	if line == nil || line["level"] != "info" || line["trace_id"] != request["trace_id"] || line["execution_id"] != request["trace_id"] || line["execution_source"] != "request" {
		t.Fatalf("the line links to its request: %v / %v", line, request)
	}

	if request["logs"] != float64(1) {
		t.Fatalf("the request counts its log lines: %v", request["logs"])
	}

	context := logContext(t, line)
	customer, _ := context["customer"].(map[string]any)
	address, _ := customer["address"].(map[string]any)

	if context["order"] != float64(7) || context["ratio"] != 0.5 || context["paid"] != true || context["took"] != "1.5s" || context["err"] != "card declined" {
		t.Fatalf("the line's attributes: %v", context)
	}

	if customer["id"] != float64(3) || address["city"] != "Kuala Lumpur" {
		t.Fatalf("a group becomes a nested object: %v", context)
	}

	if context["huge"] != float64(1<<63) {
		t.Fatalf("an unsigned number above int64 is sent as a float: %v", context["huge"])
	}
}

func TestLog_ALineBelowTheLevelIsNotSent(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/logged").AssertOK()

	if in := a.sent(t); logWith(in, "cart recalculated") != nil {
		t.Fatalf("the default level is info: %v", in.ofType("log"))
	}
}

func TestLog_ALowerLevelSendsDebugLines(t *testing.T) {
	a := newApp(t, map[string]string{"NIGHTWATCH_LOG_LEVEL": "debug"})

	a.Get("/logged").AssertOK()

	if line := logWith(a.sent(t), "cart recalculated"); line == nil || line["level"] != "debug" {
		t.Fatalf("a debug line is sent at debug: %v", line)
	}
}

func TestLog_LaravelsPerPackageLevelsGiveTheBaseLevel(t *testing.T) {
	a := newApp(t, map[string]string{"LOG_LEVEL": "info,web=debug"})

	a.Get("/logged").AssertOK()

	if in := a.sent(t); a.nw.Client().Config().LogLevel != "info" || logWith(in, "order shipped") == nil || logWith(in, "cart recalculated") != nil {
		t.Fatalf("the base level of LOG_LEVEL is info: %v / %v", a.nw.Client().Config().LogLevel, in.ofType("log"))
	}
}

func TestLog_NightwatchLogLevelWinsOverLogLevel(t *testing.T) {
	a := newApp(t, map[string]string{"NIGHTWATCH_LOG_LEVEL": "error", "LOG_LEVEL": "debug"})

	a.Get("/logged").AssertOK()

	if in := a.sent(t); len(in.ofType("log")) != 0 || a.nw.Client().Config().LogLevel != "error" {
		t.Fatalf("NIGHTWATCH_LOG_LEVEL=error leaves out an info line: %v", in.ofType("log"))
	}
}

func TestLog_FrameworkLinesBelowAWarningAreNotSent(t *testing.T) {
	a := newApp(t, map[string]string{"NIGHTWATCH_LOG_LEVEL": "debug"})

	a.Get("/cached").AssertOK()

	in := a.sent(t)

	if !a.lines.from("go.laravel.com/", "cache missed") {
		t.Fatalf("Laravel logs its cache read, and slog gives the line its caller: %v", a.lines.lines)
	}

	for _, record := range in.ofType("log") {
		t.Errorf("Omni already has the framework's own lines as records: %v", record)
	}
}

func TestLog_AFrameworkErrorLineIsSent(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/welcome?fail=1").AssertOK()
	a.Command("queue:work --stop-when-empty")

	in := a.sent(t)
	line := logWith(in, "the mail server is down")

	if !a.lines.from("go.laravel.com/", "the mail server is down") || line == nil || line["level"] != "error" {
		t.Fatalf("a failed attempt is an error line from Laravel, and it is kept: %v / %v", line, a.lines.lines)
	}

	if line["execution_id"] != one(t, in, "job-attempt")["attempt_id"] {
		t.Fatalf("the line links to the failed attempt: %v", line)
	}
}
