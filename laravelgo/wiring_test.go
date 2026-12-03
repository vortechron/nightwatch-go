package laravelgo_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"

	nightwatch "github.com/vortechron/nightwatch-go"
	nwlaravel "github.com/vortechron/nightwatch-go/laravelgo"
)

func TestInstall_ReadsTheSettingsFromTheDotEnvFile(t *testing.T) {
	t.Setenv("NIGHTWATCH_TOKEN", "")
	os.Unsetenv("NIGHTWATCH_TOKEN")

	root := t.TempDir()
	dotenv := "APP_KEY=base64:MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=\n" +
		"NIGHTWATCH_TOKEN=token-from-dotenv\nNIGHTWATCH_INGEST_URL=http://127.0.0.1:1\nNIGHTWATCH_IGNORE_PATHS=/up,/build/*\n"

	for name, content := range map[string]string{"go.mod": "module app\n", ".env": dotenv} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	t.Chdir(root)

	options := laravel.Options{}
	nw := nwlaravel.Install(&options)

	if nw.Client() != nil {
		t.Fatal("main.go runs before Laravel reads .env: there is no client yet")
	}

	app, err := laravel.New(options)
	if err != nil {
		t.Fatal(err)
	}

	cfg := nw.Client().Config()
	if !nw.Client().Enabled() || cfg.Token != "token-from-dotenv" || strings.Join(cfg.IgnorePaths, ",") != "/up,/build/*" {
		t.Fatalf("the .env file must configure the client: enabled=%v ignore=%v", nw.Client().Enabled(), cfg.IgnorePaths)
	}

	if err := app.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestInstall_ConfigureChangesTheSettingsFromTheEnvironment(t *testing.T) {
	a := newAppWith(t, nil, nwlaravel.Identify(identify), func(cfg *nightwatch.Config) { cfg.IgnorePaths = append(cfg.IgnorePaths, "/posts/*") })

	a.Get("/posts/7").AssertOK()

	if in := a.sent(t); len(in.records) != 0 {
		t.Fatalf("the path added in code is ignored: %v", in.records)
	}
}

func TestIdentify_WithoutAResolverSendsTheGuardsUserID(t *testing.T) {
	a := newAppWith(t, nil, nwlaravel.Identify(nil))

	a.ActingAs(&User{ID: 1, Name: "Ada Seeded", Email: "ada@example.com"}).Get("/posts/7").AssertOK()

	if request := one(t, a.sent(t), "request"); request["user"] != "1" {
		t.Fatalf("the request carries the id Laravel's guard holds: %v", request["user"])
	}
}

func TestOutgoingRequest_IsSentWithARedactedURL(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	t.Cleanup(upstream.Close)

	a := newApp(t, nil)
	a.Get("/proxy?to=" + upstream.URL).AssertOK()

	in := a.sent(t)
	outgoing := one(t, in, "outgoing-request")

	if outgoing["method"] != "GET" || outgoing["status_code"] != float64(204) || outgoing["execution_id"] != one(t, in, "request")["trace_id"] {
		t.Fatalf("outgoing request: %v", outgoing)
	}

	if url, _ := outgoing["url"].(string); !strings.Contains(url, "/ping") || strings.Contains(url, "abc123") {
		t.Fatalf("the url keeps its path and loses its secret: %v", outgoing["url"])
	}
}

func TestShutdown_SendsWhatIsStillWaiting(t *testing.T) {
	a := newApp(t, nil)
	a.Get("/posts/7").AssertOK()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	stopper, ok := a.nw.TracerProvider().(interface{ Shutdown(context.Context) error })
	if !ok {
		t.Fatal("Laravel shuts the provider down through this method")
	}

	if err := stopper.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}

	one(t, a.ingest, "request")
}
