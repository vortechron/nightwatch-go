package laravelgo

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/schedule"
	"go.laravel.com/web"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	nightwatch "github.com/vortechron/nightwatch-go"
)

// instrument adds what Laravel's spans do not carry.
func (n *Nightwatch) instrument(app *laravel.Registrar, client *nightwatch.Client) {
	app.Middleware(func(m *laravel.Middleware) { m.Global.Append(requests{n}) })
	app.Errors(web.Errors{Report: report})
	app.Listeners(laravel.ListenAtDispatch(markScheduledTask))
	app.LogHandler(func(next slog.Handler) slog.Handler {
		return slog.NewMultiHandler(next, newLogHandler(client))
	})
}

// requests completes the request span Laravel started: the parts of a
// Nightwatch request record that OpenTelemetry's HTTP attributes leave out.
type requests struct{ n *Nightwatch }

func (m requests) Handle(r *web.Request, next web.Next) *web.Response {
	span := trace.SpanFromContext(r.Context())

	client := m.n.enabled()
	if client == nil || !span.IsRecording() {
		return next(r)
	}

	cfg := client.Config()
	if nightwatch.PathIgnored(cfg.IgnorePaths, r.URL.Path) {
		span.SetAttributes(attribute.Bool(nightwatch.AttrIgnore, true))

		return next(r)
	}

	span.SetAttributes(
		attribute.String("server.address", r.Host),
		attribute.String("client.address", r.IP()),
		attribute.String("url.query", nightwatch.RedactQuery(r.URL.RawQuery, cfg.RedactQuery)),
		attribute.String(nightwatch.AttrHeaders, nightwatch.HeadersToJSON(r.Header, cfg.RedactHeaders)),
		attribute.Int64("http.request.body.size", max(r.ContentLength, 0)),
	)

	// MarkActive lets Sample, DontSample and AddContext find this request
	// from the handler's context.
	response := next(r.WithContext(nightwatch.MarkActive(r.Context())))

	route := r.Route()
	span.SetAttributes(
		attribute.String(nightwatch.AttrRouteName, route.Name),
		attribute.String(nightwatch.AttrRouteAction, route.Handler),
	)

	return response
}

// Identify returns the middleware that attaches the signed-in user to the
// request, so Omni shows who made it. Append it to the web (or API)
// middleware group after the middleware that signs the user in:
//
//	m.Web.Append(auth.Session[models.User]{})
//	m.Web.Append(nwlaravel.Identify(func(r *web.Request) nightwatch.User {
//		user := auth.User[models.User](r)
//		if user == nil {
//			return nightwatch.User{}
//		}
//
//		return nightwatch.User{ID: strconv.FormatInt(user.ID, 10), Name: user.Name, Username: user.Email}
//	}))
//
// A nil resolve sends only the id Laravel's guard holds (auth.ID): the
// request then shows its user, but Omni gets no name for the user page. The
// user is read before the handler runs, and again after it when there was
// none, so the request that signs a user in carries that user.
func Identify(resolve func(r *web.Request) nightwatch.User) web.Middleware {
	if resolve == nil {
		resolve = func(r *web.Request) nightwatch.User { return nightwatch.User{ID: auth.ID(r)} }
	}

	return web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
		user := resolve(r)
		if user.ID != "" {
			return next(r.WithContext(nightwatch.SetUser(r.Context(), user)))
		}

		response := next(r)
		nightwatch.SetUser(r.Context(), resolve(r))

		return response
	})
}

// report is Laravel's error reporting hook. Laravel calls it for every server
// failure: a request that fails with a 5xx error or a panic, an error passed
// to r.Report or laravel.Report, and the error a command, a job or a
// scheduled task ends with. A Go error has no stack, so only a panic gets a
// file and a line.
func report(ctx context.Context, err error) {
	var stack string
	if panicked, ok := errors.AsType[*web.PanicError](err); ok {
		stack = string(panicked.Stack)
	}

	nightwatch.RecordExceptionWithStack(trace.SpanFromContext(ctx), err, stack, false)
}

// markScheduledTask turns the span of a scheduled task into a Nightwatch
// scheduled task. Laravel gives that span a name and nothing else, so the
// span alone cannot be told from a span the application started.
func markScheduledTask(ctx context.Context, event schedule.TaskStarting) error {
	task := event.Task

	trace.SpanFromContext(ctx).SetAttributes(
		attribute.String(nightwatch.AttrRecord, nightwatch.RecordScheduledTask),
		attribute.String(nightwatch.AttrTaskName, task.Name),
		attribute.String(nightwatch.AttrTaskCommand, strings.TrimSpace(task.CommandLine(""))),
		attribute.String(nightwatch.AttrTaskCron, task.Expression),
		attribute.String(nightwatch.AttrTaskTimezone, "UTC"),
		attribute.Int64(nightwatch.AttrTaskRepeat, int64(task.Repeat.Seconds())),
		attribute.Bool(nightwatch.AttrTaskOneServer, task.OnOneRunner),
	)

	return nil
}
