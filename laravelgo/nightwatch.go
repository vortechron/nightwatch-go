// Package laravelgo reports a Laravel Go application (go.laravel.com) to Omni
// as Nightwatch records.
//
// Laravel Go traces requests, queries, commands, jobs and the rest with
// OpenTelemetry. This package gives Laravel a tracer provider whose spans go
// to the Nightwatch translator, and adds what the spans do not carry: the
// client address, the route name, ignored paths, reported errors, the
// signed-in user and the kind of each span.
//
//	func main() {
//		options := bootstrap.Options()
//		nwlaravel.Install(&options)
//		laravel.Run(options)
//	}
package laravelgo

import (
	"context"
	"errors"
	"os"
	"sync/atomic"

	laravel "go.laravel.com"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	nightwatch "github.com/vortechron/nightwatch-go"
)

// laravelScope is the instrumentation scope of Laravel's own spans.
const laravelScope = "go.laravel.com"

// Nightwatch is the Laravel Go package that sends the application's telemetry
// to Omni. Build it with Install or New.
type Nightwatch struct {
	configure []func(cfg *nightwatch.Config)
	provider  *sdktrace.TracerProvider
	client    atomic.Pointer[nightwatch.Client]
	mails     mailables
}

// Install adds Nightwatch to the application's options: the package and the
// tracer provider. Call it in main.go, not in bootstrap/app.go, so tests that
// build the application from bootstrap.Options send nothing.
//
// The NIGHTWATCH_* settings are read when Laravel starts, from the same
// environment Laravel reads: the .env file beneath the process environment.
// Each configure function changes the settings after that.
func Install(options *laravel.Options, configure ...func(cfg *nightwatch.Config)) *Nightwatch {
	n := New(configure...)
	options.Packages = append(options.Packages, n)
	options.TracerProvider = n.TracerProvider()

	return n
}

// New returns the package without installing it. List it in
// laravel.Options.Packages and set its TracerProvider as
// laravel.Options.TracerProvider; both are needed.
func New(configure ...func(cfg *nightwatch.Config)) *Nightwatch {
	n := &Nightwatch{configure: configure}
	n.provider = sdktrace.NewTracerProvider(
		sdktrace.WithSampler(enabledSampler{n}),
		sdktrace.WithSpanProcessor(nightwatch.QueryCallerProcessor(laravelScope)),
		sdktrace.WithSpanProcessor(sdktrace.NewBatchSpanProcessor(exporter{n})),
	)

	return n
}

// Register builds the client from the application's environment and adds the
// middleware, the error reporting and the listeners. Laravel calls it once
// while the application starts.
func (n *Nightwatch) Register(app *laravel.Registrar) error {
	env := app.Env()
	hostname, _ := os.Hostname()

	getenv := func(name string) string { return env.String(name, "") }
	cfg := nightwatch.ConfigFromEnv(getenv, hostname)

	if getenv("NIGHTWATCH_LOG_LEVEL") == "" {
		cfg.LogLevel = logLevel(getenv("LOG_LEVEL"))
	}

	for _, change := range n.configure {
		change(&cfg)
	}

	client := nightwatch.New(cfg)
	client.Start()
	n.client.Store(client)

	if client.Enabled() {
		n.instrument(app, client)
	}

	return nil
}

// TracerProvider is the provider for laravel.Options.TracerProvider. Laravel
// shuts it down when the application exits, which sends what is still waiting.
func (n *Nightwatch) TracerProvider() trace.TracerProvider { return provider{n.provider, n} }

// Client returns the Nightwatch client, for the filter and redaction
// callbacks (RejectQueries, RedactRequests ...). It is nil until Laravel has
// started the application.
func (n *Nightwatch) Client() *nightwatch.Client { return n.client.Load() }

// Flush sends every finished span and record now.
func (n *Nightwatch) Flush(ctx context.Context) error {
	err := n.provider.ForceFlush(ctx)

	if client := n.enabled(); client != nil {
		client.Flush(ctx)
	}

	return err //nolint:wrapcheck // the SDK's error says enough
}

// enabled returns the client when it sends records, else nil.
func (n *Nightwatch) enabled() *nightwatch.Client {
	if client := n.client.Load(); client != nil && client.Enabled() {
		return client
	}

	return nil
}

// provider is the SDK provider with a Shutdown that also stops the client.
type provider struct {
	*sdktrace.TracerProvider

	n *Nightwatch
}

// Shutdown hands the last spans to the client, then sends what it holds.
func (p provider) Shutdown(ctx context.Context) error {
	err := p.TracerProvider.Shutdown(ctx)

	if client := p.n.client.Load(); client != nil {
		err = errors.Join(err, client.Shutdown(ctx))
	}

	return err
}

// enabledSampler records spans only while the client sends records, so an
// application without a token pays nothing. Nightwatch does its own sampling
// per execution, so every span of an enabled client is recorded.
type enabledSampler struct{ n *Nightwatch }

func (s enabledSampler) ShouldSample(p sdktrace.SamplingParameters) sdktrace.SamplingResult {
	decision := sdktrace.Drop
	if s.n.enabled() != nil {
		decision = sdktrace.RecordAndSample
	}

	return sdktrace.SamplingResult{Decision: decision, Tracestate: trace.SpanContextFromContext(p.ParentContext).TraceState()}
}

func (enabledSampler) Description() string { return "NightwatchEnabled" }

// exporter hands Laravel's ended spans to the translator.
type exporter struct{ n *Nightwatch }

func (e exporter) ExportSpans(_ context.Context, spans []sdktrace.ReadOnlySpan) error {
	if client := e.n.enabled(); client != nil {
		client.Translator().AddSpans(describe(spans, &e.n.mails))
	}

	return nil
}

func (exporter) Shutdown(context.Context) error { return nil }
