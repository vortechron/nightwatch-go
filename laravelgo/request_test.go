package laravelgo_test

import (
	"strings"
	"testing"
)

func TestRequest_SendsARequestAndItsLinkedQuery(t *testing.T) {
	a := newApp(t, nil)

	a.WithIP("203.0.113.9").Get("/posts/7?page=2").AssertOK()

	in := a.sent(t)
	request, query := one(t, in, "request"), one(t, in, "query")

	if request["method"] != "GET" || request["route_path"] != "/posts/{post}" || request["status_code"] != float64(200) {
		t.Fatalf("request: %v", request)
	}

	if url, _ := request["url"].(string); !strings.HasSuffix(url, "/posts/7?page=2") || !strings.HasPrefix(url, "http") {
		t.Fatalf("the url holds scheme, host, path and query: %v", request["url"])
	}

	if request["route_name"] != "posts.show" || request["ip"] != "203.0.113.9" || request["queries"] != float64(1) {
		t.Fatalf("route name, ip and query count: %v", request)
	}

	if query["sql"] != "select count(*) from users where id > ?" || query["execution_source"] != "request" {
		t.Fatalf("query: %v", query)
	}

	if query["execution_id"] != request["trace_id"] || query["trace_id"] != request["trace_id"] || query["execution_preview"] != "GET /posts/7" {
		t.Fatalf("the query must link to the request: %v / %v", query, request)
	}

	if len(in.tokens) == 0 || in.tokens[0] != "Bearer test-token" {
		t.Fatalf("the token from the app's environment signs the batch: %v", in.tokens)
	}
}

func TestRequest_IgnoredPathSendsNothing(t *testing.T) {
	a := newApp(t, map[string]string{"NIGHTWATCH_IGNORE_PATHS": "/assets/*"})

	a.Get("/assets/app.js").AssertOK()

	if in := a.sent(t); len(in.ofType("request")) != 0 || len(in.ofType("query")) != 0 {
		t.Fatalf("an ignored path sends no request and no query: %v", in.records)
	}

	a.Get("/posts/7").AssertOK()
	one(t, a.sent(t), "request")
}

func TestRequest_SampledOutSendsNothing(t *testing.T) {
	a := newApp(t, map[string]string{"NIGHTWATCH_REQUEST_SAMPLE_RATE": "0"})

	a.Get("/posts/7").AssertOK()

	if in := a.sent(t); len(in.records) != 0 {
		t.Fatalf("a sample rate of 0 sends nothing: %v", in.records)
	}
}

func TestRequest_RedactsQueryStringAndHeaders(t *testing.T) {
	a := newApp(t, nil)

	a.WithHeader("Authorization", "Bearer hunter2").Get("/posts/7?token=abc123").AssertOK()

	request := one(t, a.sent(t), "request")
	if raw := request["url"].(string) + request["headers"].(string); strings.Contains(raw, "abc123") || strings.Contains(raw, "hunter2") {
		t.Fatalf("secrets must be redacted before they leave: %v", raw)
	}
}

func TestDisabled_WithoutATokenNothingIsSent(t *testing.T) {
	a := newApp(t, map[string]string{"NIGHTWATCH_TOKEN": ""})

	a.Get("/posts/7").AssertOK()

	if in := a.sent(t); len(in.records) != 0 {
		t.Fatalf("no token, no records: %v", in.records)
	}
}

func TestRequest_TheHelpersWorkInsideAHandler(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/quiet").AssertOK()

	if in := a.sent(t); len(in.records) != 0 {
		t.Fatalf("DontSample drops the request: %v", in.records)
	}

	a.Get("/tagged").AssertOK()

	if request := one(t, a.sent(t), "request"); request["context"] != `{"plan":"pro"}` {
		t.Fatalf("AddContext reaches the request record: %v", request["context"])
	}
}
