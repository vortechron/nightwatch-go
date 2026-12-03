package laravelgo_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/cache"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/httpclient"
	"go.laravel.com/laraveltest"
	"go.laravel.com/mail"
	"go.laravel.com/queue"
	"go.laravel.com/routing"
	"go.laravel.com/schedule"
	"go.laravel.com/schema"
	"go.laravel.com/web"

	nightwatch "github.com/vortechron/nightwatch-go"
	"github.com/vortechron/nightwatch-go/internal/omnirules"
	nwlaravel "github.com/vortechron/nightwatch-go/laravelgo"
)

// User is the app's model, the type auth.Session loads.
type User struct {
	ID            int64
	Name          string
	Email         string
	Password      string
	RememberToken *string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// SendWelcome is a queued job that runs one query.
type SendWelcome struct {
	Fail bool
}

func (j SendWelcome) Handle(ctx context.Context) error {
	if _, err := db.Exec(ctx, "update users set name = name where id = ?", 1); err != nil {
		return err
	}

	if j.Fail {
		return errors.New("the mail server is down")
	}

	return nil
}

// Welcome is a mailable with two recipients.
type Welcome struct{}

func (Welcome) Build() mail.Message {
	return mail.Message{
		Subject: "Welcome aboard",
		Text:    "Hello",
		To:      []mail.Address{mail.Addr("ada@example.com")},
		CC:      []mail.Address{mail.Addr("boss@example.com")},
	}
}

// seenLine is a log line as the application's logger received it.
type seenLine struct {
	level    slog.Level
	message  string
	function string
}

// lineSpy sits outside every package's log handler, so it sees each line
// Laravel and the application write, with the function that logged it.
type lineSpy struct {
	mu     sync.Mutex
	lines  []seenLine
	logger *slog.Logger
}

// wrap keeps the logger built on the handler, which Laravel sets as the
// default logger only when it runs the application, not in a test.
func (s *lineSpy) wrap(next slog.Handler, _ *config.Env) (slog.Handler, error) {
	handler := spyHandler{next, s}
	s.logger = slog.New(handler)

	return handler, nil
}

func (s *lineSpy) from(prefix, message string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	for _, line := range s.lines {
		if line.message == message && strings.HasPrefix(line.function, prefix) {
			return true
		}
	}

	return false
}

type spyHandler struct {
	slog.Handler

	spy *lineSpy
}

func (h spyHandler) Handle(ctx context.Context, record slog.Record) error {
	frame, _ := runtime.CallersFrames([]uintptr{record.PC}).Next()

	h.spy.mu.Lock()
	h.spy.lines = append(h.spy.lines, seenLine{record.Level, record.Message, frame.Function})
	h.spy.mu.Unlock()

	return h.Handler.Handle(ctx, record)
}

func (h spyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return spyHandler{h.Handler.WithAttrs(attrs), h.spy}
}

func (h spyHandler) WithGroup(name string) slog.Handler {
	return spyHandler{h.Handler.WithGroup(name), h.spy}
}

// ingest is a fake Omni that keeps every record it was sent.
type ingest struct {
	server  *httptest.Server
	mu      sync.Mutex
	records []map[string]any
	tokens  []string
	// rejected holds the reason for each batch Omni's own rules refuse.
	rejected []string
}

func newIngest(t *testing.T) *ingest {
	t.Helper()

	in := &ingest{}
	in.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		packed, _ := io.ReadAll(r.Body)
		if _, rejected := omnirules.Validate(packed, r.Header.Get("Content-Encoding")); rejected != nil {
			in.mu.Lock()
			in.rejected = append(in.rejected, rejected.Error())
			in.mu.Unlock()
		}

		reader, err := gzip.NewReader(bytes.NewReader(packed))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		raw, _ := io.ReadAll(reader)

		var body struct {
			Records []map[string]any `json:"records"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)

			return
		}

		in.mu.Lock()
		in.records = append(in.records, body.Records...)
		in.tokens = append(in.tokens, r.Header.Get("Authorization"))
		in.mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(in.server.Close)

	return in
}

func (in *ingest) ofType(kind string) []map[string]any {
	in.mu.Lock()
	defer in.mu.Unlock()

	var out []map[string]any
	for _, record := range in.records {
		if record["t"] == kind {
			out = append(out, record)
		}
	}

	return out
}

func createUsers(ctx context.Context) error {
	if err := queue.CreateTables(ctx); err != nil {
		return err
	}

	return schema.Create(ctx, "users", func(table *schema.Blueprint) {
		table.ID()
		table.String("name")
		table.String("email").Unique()
		table.String("password")
		table.RememberToken()
		table.Timestamps()
	})
}

func routes(route *routing.Router, _ *config.Config) {
	route.Get("/posts/{post}", func(r *web.Request) *web.Response {
		count, err := db.SelectOne[int](r, "select count(*) from users where id > ?", 0)
		if err != nil {
			return web.Fail(err)
		}

		return web.JSON(map[string]int{"users": count})
	}).Name("posts.show")
	route.Get("/welcome", func(r *web.Request) *web.Response {
		if _, err := queue.Dispatch(r, SendWelcome{Fail: r.URL.Query().Get("fail") != ""}); err != nil {
			return web.Fail(err)
		}

		return web.Text("queued")
	})
	route.Get("/proxy", func(r *web.Request) *web.Response {
		if _, err := httpclient.Get(r, r.URL.Query().Get("to")+"/ping?token=abc123"); err != nil {
			return web.Fail(err)
		}

		return web.Text("ok")
	})
	route.Get("/sign-in", func(r *web.Request) *web.Response {
		user, err := db.SelectOne[User](r, "select * from users where id = ?", 1)
		if err != nil {
			return web.Fail(err)
		}

		if err := auth.Login(r, &user, false); err != nil {
			return web.Fail(err)
		}

		return web.Text("welcome")
	})
	route.Get("/quiet", func(r *web.Request) *web.Response {
		nightwatch.DontSample(r)

		return web.Text("ok")
	})
	route.Get("/tagged", func(r *web.Request) *web.Response {
		nightwatch.AddContext(r, "plan", "pro")

		return web.Text("ok")
	})
	route.Get("/broken", func(*web.Request) *web.Response {
		return web.Fail(errors.New("the payment gateway timed out"))
	})
	route.Get("/panic", func(*web.Request) *web.Response { panic("nil map write") })
	route.Get("/missing", func(*web.Request) *web.Response { return web.Abort(http.StatusNotFound) })
	route.Get("/assets/app.js", func(r *web.Request) *web.Response {
		if _, err := db.SelectOne[int](r, "select 1"); err != nil {
			return web.Fail(err)
		}

		return web.Text("js")
	})
	route.Get("/logged", func(r *web.Request) *web.Response {
		slog.InfoContext(r, "order shipped", "order", 7, "ratio", 0.5, "paid", true,
			slog.Group("customer", "id", 3, slog.Group("address", "city", "Kuala Lumpur")),
			slog.Duration("took", 1500*time.Millisecond), "err", errors.New("card declined"), "huge", uint64(1<<63))
		slog.DebugContext(r, "cart recalculated", "items", 2)

		return web.Text("ok")
	})
	route.Get("/mail", func(r *web.Request) *web.Response {
		if err := mail.Send(r, Welcome{}); err != nil {
			return web.Fail(err)
		}

		return web.Text("sent")
	})
	route.Get("/cached", func(r *web.Request) *web.Response {
		_, _, _ = cache.Get[string](r, "greeting")
		_ = cache.Put(r, "greeting", "hello", time.Minute)
		_, _, _ = cache.Get[string](r, "greeting")
		_ = cache.Forget(r, "greeting")

		return web.Text("ok")
	})
}

func identify(r *web.Request) nightwatch.User {
	user := auth.User[User](r)
	if user == nil {
		return nightwatch.User{}
	}

	return nightwatch.User{ID: strconv.FormatInt(user.ID, 10), Name: user.Name, Username: user.Email}
}

type app struct {
	*laraveltest.Client
	nw     *nwlaravel.Nightwatch
	ingest *ingest
	lines  *lineSpy
}

// newApp builds a Laravel Go application on a SQLite file with Nightwatch
// installed the way an application's main.go does, pointed at a fake Omni.
func newApp(t *testing.T, env map[string]string) *app {
	t.Helper()

	return newAppWith(t, env, nwlaravel.Identify(identify))
}

// newAppWith is newApp with its own user middleware and Install options.
func newAppWith(t *testing.T, env map[string]string, users web.Middleware, configure ...func(*nightwatch.Config)) *app {
	t.Helper()

	in, lines := newIngest(t), &lineSpy{}
	dir := t.TempDir()
	options := laravel.Options{
		LogHandler: lines.wrap,
		Routes:     laravel.Routes{Web: routes},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Web.Append(auth.Session[User]{})
			m.Web.Append(users)
		},
		Drivers:    []db.Driver{sqlite.Driver},
		Migrations: []db.Migration{{Name: "0001_create_users_table", Run: createUsers}},
		Jobs:       []any{SendWelcome{}},
		Schedule: func(_ context.Context, s *schedule.Schedule) {
			s.Call("prune-users", func(ctx context.Context) error {
				_, err := db.Exec(ctx, "delete from users where id < ?", 0)

				return err
			}).EveryMinute()
		},
	}
	nw := nwlaravel.Install(&options, configure...)

	vars := map[string]string{
		"DATABASE_URL":          "sqlite:" + dir + "/app.sqlite",
		"QUEUE_CONNECTION":      "database",
		"NIGHTWATCH_TOKEN":      "test-token",
		"NIGHTWATCH_INGEST_URL": in.server.URL,
	}
	for key, value := range env {
		vars[key] = value
	}

	client := laraveltest.New(t, options, laraveltest.Env(vars))
	client.Command("migrate --force").AssertSuccessful()

	if _, err := db.Exec(client.Context(), "insert into users (name, email, password, created_at, updated_at) values (?, ?, ?, ?, ?)", "Ada Seeded", "ada@example.com", "x", time.Now(), time.Now()); err != nil {
		t.Fatal(err)
	}

	previous := slog.Default()
	slog.SetDefault(lines.logger)
	t.Cleanup(func() { slog.SetDefault(previous) })

	a := &app{Client: client, nw: nw, ingest: in, lines: lines}
	a.sent(t)
	in.mu.Lock()
	in.records = nil
	in.mu.Unlock()

	return a
}

// sent flushes the client and returns the fake Omni.
func (a *app) sent(t *testing.T) *ingest {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	if err := a.nw.Flush(ctx); err != nil {
		t.Fatal(err)
	}

	if len(a.ingest.rejected) > 0 {
		t.Fatalf("Omni would reject a batch: %v", a.ingest.rejected)
	}

	return a.ingest
}

func one(t *testing.T, in *ingest, kind string) map[string]any {
	t.Helper()

	records := in.ofType(kind)
	if len(records) != 1 {
		t.Fatalf("want one %s record, got %d: %v", kind, len(records), records)
	}

	return records[0]
}
