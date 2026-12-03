package laravelgo_test

import "testing"

func TestMail_ASentEmailSendsAMailRecord(t *testing.T) {
	a := newApp(t, nil)

	a.Get("/mail").AssertOK()

	in := a.sent(t)
	record, request := one(t, in, "mail"), one(t, in, "request")

	if record["mailer"] != "log" || record["class"] != "laravelgo_test.Welcome" || record["to"] != float64(2) || record["failed"] != false {
		t.Fatalf("mail: %v", record)
	}

	if record["subject"] != "" || record["cc"] != float64(0) || record["bcc"] != float64(0) || record["attachments"] != float64(0) {
		t.Fatalf("Laravel exports no subject, cc, bcc or attachments: %v", record)
	}

	if record["execution_id"] != request["trace_id"] || request["mail"] != float64(1) {
		t.Fatalf("the mail links to its request: %v / %v", record, request)
	}
}
