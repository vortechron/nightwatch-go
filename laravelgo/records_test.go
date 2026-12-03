package laravelgo_test

import (
	"strings"
	"testing"
)

func TestException_AFailedRequestSendsAnException(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/broken").AssertStatus(500)

	in := a.sent(t)
	request, exception := one(t, in, "request"), one(t, in, "exception")

	if exception["message"] != "the payment gateway timed out" || exception["class"] != "*errors.errorString" || exception["handled"] != false {
		t.Fatalf("exception: %v", exception)
	}

	if exception["execution_id"] != request["trace_id"] || request["exceptions"] != float64(1) || request["status_code"] != float64(500) {
		t.Fatalf("the exception must link to its request: %v / %v", exception, request)
	}
}

func TestException_APanicSendsItsStack(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/panic").AssertStatus(500)

	in := a.sent(t)
	exception := one(t, in, "exception")

	if exception["class"] != "panic" || exception["message"] != "panic: nil map write" {
		t.Fatalf("exception: %v", exception)
	}

	if file, _ := exception["file"].(string); !strings.HasSuffix(file, "app_test.go") || exception["line"] == float64(0) {
		t.Fatalf("the panic's own stack gives the file and line: %v:%v", exception["file"], exception["line"])
	}
}

func TestException_AnExpectedOutcomeSendsNone(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/missing").AssertStatus(404)

	in := a.sent(t)
	if one(t, in, "request")["status_code"] != float64(404) || len(in.ofType("exception")) != 0 {
		t.Fatalf("a 404 is not an exception: %v", in.records)
	}
}

func TestUser_ASignedInUserSendsAUserRecord(t *testing.T) {
	a := newApp(t, nil)

	a.ActingAs(&User{ID: 1, Name: "Ada Seeded", Email: "ada@example.com"}).Get("/posts/7").AssertOK()

	in := a.sent(t)
	user, request := one(t, in, "user"), one(t, in, "request")

	if user["id"] != "1" || user["name"] != "Ada Seeded" || user["username"] != "ada@example.com" {
		t.Fatalf("user: %v", user)
	}

	if request["user"] != "1" || one(t, in, "query")["user"] != "1" {
		t.Fatalf("the request and its query carry the user id: %v", request)
	}
}

func TestUser_TheRequestThatSignsInCarriesTheUser(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/sign-in").AssertOK()

	in := a.sent(t)
	if one(t, in, "user")["username"] != "ada@example.com" || one(t, in, "request")["user"] != "1" {
		t.Fatalf("the user signed in during the request: %v", in.records)
	}
}

func TestUser_AGuestSendsNoUserRecord(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/posts/7").AssertOK()

	in := a.sent(t)
	if len(in.ofType("user")) != 0 || one(t, in, "request")["user"] != "" {
		t.Fatalf("a guest has no user: %v", in.records)
	}
}

func TestCommand_SendsACommandAndItsQueries(t *testing.T) {
	a := newApp(t, nil)

	a.Command("migrate:status").AssertSuccessful()

	in := a.sent(t)
	command := one(t, in, "command")

	if command["name"] != "migrate:status" || command["exit_code"] != float64(0) {
		t.Fatalf("command: %v", command)
	}

	queries := in.ofType("query")
	if len(queries) == 0 || queries[0]["execution_source"] != "command" || queries[0]["execution_id"] != command["trace_id"] {
		t.Fatalf("the command's queries link to it: %v", queries)
	}
}

func TestJob_AnAttemptSendsAJobAttemptAndItsQuery(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/welcome").AssertOK()
	request := one(t, a.sent(t), "request")
	a.Command("queue:work --stop-when-empty").AssertSuccessful()

	in := a.sent(t)
	attempt := one(t, in, "job-attempt")

	var query map[string]any
	for _, candidate := range in.ofType("query") {
		if strings.HasPrefix(candidate["sql"].(string), "update users") {
			query = candidate
		}
	}

	if name, _ := attempt["name"].(string); !strings.HasSuffix(name, "SendWelcome") || attempt["status"] != "processed" || attempt["attempt"] != float64(1) {
		t.Fatalf("job attempt: %v", attempt)
	}

	if attempt["job_id"] == "" || attempt["queue"] == "" || attempt["connection"] == "" {
		t.Fatalf("the attempt names its job id, queue and connection: %v", attempt)
	}

	if query["execution_source"] != "job" || query["execution_id"] != attempt["attempt_id"] {
		t.Fatalf("the query links to the attempt: %v / %v", query, attempt)
	}

	if attempt["trace_id"] != request["trace_id"] {
		t.Fatalf("the attempt continues the trace of the request that queued it: %v / %v", attempt["trace_id"], request["trace_id"])
	}
}

func TestJob_AFailedAttemptSendsAnException(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/welcome?fail=1").AssertOK()
	a.Command("queue:work --stop-when-empty")

	in := a.sent(t)
	attempt, exception := one(t, in, "job-attempt"), one(t, in, "exception")

	if attempt["status"] != "failed" || exception["message"] != "the mail server is down" || exception["execution_id"] != attempt["attempt_id"] {
		t.Fatalf("a failed attempt: %v / %v", attempt, exception)
	}
}

func TestSchedule_ADueTaskSendsAScheduledTask(t *testing.T) {
	a := newApp(t, nil)

	a.Command("schedule:run").AssertSuccessful()

	in := a.sent(t)
	task := one(t, in, "scheduled-task")

	if task["name"] != "prune-users" || task["cron"] != "* * * * *" || task["status"] != "processed" {
		t.Fatalf("scheduled task: %v", task)
	}

	var linked bool
	for _, query := range in.ofType("query") {
		if query["execution_source"] == "schedule" && query["execution_id"] == task["trace_id"] && strings.HasPrefix(query["sql"].(string), "delete from users") {
			linked = true
		}
	}

	if !linked {
		t.Fatalf("the task's query links to it: %v", in.ofType("query"))
	}

	if one(t, in, "command")["name"] != "schedule:run" {
		t.Fatalf("schedule:run is a command of its own: %v", in.ofType("command"))
	}
}

func TestCache_ReadsWritesAndDeletesSendCacheEvents(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/cached").AssertOK()

	in := a.sent(t)

	var kinds []string
	for _, event := range in.ofType("cache-event") {
		if event["key"] != "greeting" || event["store"] == "" {
			t.Fatalf("cache event: %v", event)
		}

		kinds = append(kinds, event["type"].(string))
	}

	if got := strings.Join(kinds, ","); got != "miss,write,hit,delete" {
		t.Fatalf("cache events: %s", got)
	}

	if one(t, in, "request")["cache_events"] != float64(4) {
		t.Fatalf("the request counts its cache events: %v", one(t, in, "request"))
	}
}
