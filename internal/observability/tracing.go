// Package observability provides built-in OpenTelemetry tracing for the service.
//
// Tracing is a no-op by default. It only starts when explicitly enabled (see
// Enabled), so local development and CI behave exactly as before and startup is
// never blocked on an unreachable collector.
package observability

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	semconv "go.opentelemetry.io/otel/semconv/v1.26.0"
	"gorm.io/plugin/opentelemetry/tracing"
)

const (
	// defaultServiceName is used when no service name can be resolved from the
	// environment or the .apsorc file.
	defaultServiceName = "apso-go-service"
	// serviceVersion is reported as service.version on every trace.
	serviceVersion = "1.0.0"
)

// noopShutdown is returned whenever tracing is disabled so callers can always
// defer the shutdown func without a nil check.
func noopShutdown(context.Context) error { return nil }

// Enabled reports whether tracing should be initialized.
//
// Precedence mirrors the TS template:
//   - OTEL_ENABLED, when set, is authoritative (truthy enables, falsy disables).
//   - Otherwise, tracing is enabled only when OTEL_EXPORTER_OTLP_ENDPOINT is set.
func Enabled() bool {
	// APSO_TELEMETRY=off always wins, even on Apso-hosted deploys.
	if v := strings.TrimSpace(os.Getenv("APSO_TELEMETRY")); v != "" && !truthy(v) {
		return false
	}
	if v := strings.TrimSpace(os.Getenv("OTEL_ENABLED")); v != "" {
		return truthy(v)
	}
	return strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")) != ""
}

// ServiceName resolves the service.name reported on traces:
// OTEL_SERVICE_NAME, then APP_NAME, then the .apsorc serviceName (if readable),
// then a sensible default.
func ServiceName() string {
	if v := strings.TrimSpace(os.Getenv("OTEL_SERVICE_NAME")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("APP_NAME")); v != "" {
		return v
	}
	if v := serviceNameFromApsorc(); v != "" {
		return v
	}
	return defaultServiceName
}

// InitTracing sets up an OTLP HTTP trace exporter and a global TracerProvider.
//
// When tracing is disabled it is a pure no-op: no exporter is registered, no
// network connection is attempted, and the returned shutdown func does nothing.
// InitTracing never panics; setup failures are returned as errors so the caller
// can decide to continue without tracing rather than crashing the service.
func InitTracing(ctx context.Context) (shutdown func(context.Context) error, err error) {
	if !Enabled() {
		return noopShutdown, nil
	}

	// The OTLP HTTP exporter reads OTEL_EXPORTER_OTLP_ENDPOINT (and related
	// OTEL_* vars) from the environment. Construction does not dial the
	// collector, so an unreachable endpoint cannot block startup here.
	exporter, err := otlptracehttp.New(ctx)
	if err != nil {
		return noopShutdown, fmt.Errorf("otel: create OTLP trace exporter: %w", err)
	}

	res, err := resource.Merge(
		resource.Default(),
		resource.NewWithAttributes(
			semconv.SchemaURL,
			append([]attribute.KeyValue{
				semconv.ServiceName(ServiceName()),
				semconv.ServiceVersion(serviceVersion),
			}, identityAttributes()...)...,
		),
	)
	if err != nil {
		// Fall back to a resource carrying just our attributes rather than failing.
		res = resource.NewWithAttributes(
			semconv.SchemaURL,
			semconv.ServiceName(ServiceName()),
			semconv.ServiceVersion(serviceVersion),
		)
	}

	tp := newTracerProvider(exporter, sdktrace.WithResource(res))

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	fmt.Printf("[otel] tracing enabled (service.name=%s, endpoint=%s)\n",
		ServiceName(), endpointForLog())

	return tp.Shutdown, nil
}

// SQLCaptureEnabled reports whether SQL statement text may ride on DB spans.
// It is off unless APSO_TRACE_SQL is truthy, because the text carries
// customer literals and hosted services export spans to an Apso collector.
func SQLCaptureEnabled() bool {
	return truthy(os.Getenv("APSO_TRACE_SQL"))
}

// GormPluginOptions are the GORM tracing plugin options cmd/main.go uses. With
// SQL capture off, literals are not interpolated into the span's query text.
func GormPluginOptions() []tracing.Option {
	if SQLCaptureEnabled() {
		return []tracing.Option{tracing.WithoutMetrics()}
	}
	return []tracing.Option{tracing.WithoutMetrics(), tracing.WithoutQueryVariables()}
}

// newTracerProvider is the one place the provider is built, so tests and
// InitTracing share the export path, including SQL redaction.
func newTracerProvider(exp sdktrace.SpanExporter, opts ...sdktrace.TracerProviderOption) *sdktrace.TracerProvider {
	return sdktrace.NewTracerProvider(append([]sdktrace.TracerProviderOption{sdktrace.WithBatcher(newExporter(exp))}, opts...)...)
}

// newExporter wraps exp so SQL statement attributes are dropped, unless SQL
// capture is enabled.
func newExporter(exp sdktrace.SpanExporter) sdktrace.SpanExporter {
	if SQLCaptureEnabled() {
		return exp
	}
	return redactingExporter{exp}
}

// sqlStatementKeys are the current and legacy semconv keys for SQL text.
var sqlStatementKeys = map[attribute.Key]bool{"db.query.text": true, "db.statement": true}

// redactingExporter forwards spans with SQL statement attributes removed. It
// never writes to the input slice or to the spans themselves.
type redactingExporter struct{ sdktrace.SpanExporter }

func (r redactingExporter) ExportSpans(ctx context.Context, spans []sdktrace.ReadOnlySpan) error {
	out := make([]sdktrace.ReadOnlySpan, len(spans))
	for i, s := range spans {
		out[i] = redactedSpan{s}
	}
	return r.SpanExporter.ExportSpans(ctx, out)
}

type redactedSpan struct{ sdktrace.ReadOnlySpan }

// isDB reports whether the span came from a database client, whose error text
// (for example a Postgres unique violation) can echo a customer literal.
func (s redactedSpan) isDB() bool {
	for _, kv := range s.ReadOnlySpan.Attributes() {
		if kv.Key == "db.system.name" || kv.Key == "db.system" {
			return true
		}
	}
	return false
}

// Status keeps the code but drops the description on DB spans, because the
// GORM plugin sets it to the database error text.
func (s redactedSpan) Status() sdktrace.Status {
	st := s.ReadOnlySpan.Status()
	if s.isDB() {
		st.Description = ""
	}
	return st
}

// Events drops exception.message from DB spans' exception events, for the
// same reason as Status. exception.type stays so the error kind is visible.
func (s redactedSpan) Events() []sdktrace.Event {
	in := s.ReadOnlySpan.Events()
	if !s.isDB() {
		return in
	}
	out := make([]sdktrace.Event, len(in))
	for i, e := range in {
		attrs := make([]attribute.KeyValue, 0, len(e.Attributes))
		for _, kv := range e.Attributes {
			if kv.Key != "exception.message" {
				attrs = append(attrs, kv)
			}
		}
		e.Attributes = attrs
		out[i] = e
	}
	return out
}

func (s redactedSpan) Attributes() []attribute.KeyValue {
	in := s.ReadOnlySpan.Attributes()
	out := make([]attribute.KeyValue, 0, len(in))
	for _, kv := range in {
		if !sqlStatementKeys[kv.Key] {
			out = append(out, kv)
		}
	}
	return out
}

// truthy interprets common truthy string values.
func truthy(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

// endpointForLog returns the configured endpoint for logging purposes only.
func endpointForLog() string {
	if v := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_TRACES_ENDPOINT")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("OTEL_EXPORTER_OTLP_ENDPOINT")); v != "" {
		return v
	}
	return "(SDK default)"
}

// apsorcIdentity is the identity the CLI writes into .apsorc at registration.
type apsorcIdentity struct {
	ServiceName string `json:"serviceName"`
	Name        string `json:"name"`
	ServiceID   string `json:"serviceId"`
	WorkspaceID string `json:"workspaceId"`
}

// readApsorc returns the identity from .apsorc. Any error (missing file, bad
// JSON) yields an empty identity.
func readApsorc() apsorcIdentity {
	for _, path := range []string{".apsorc", "../.apsorc"} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var cfg apsorcIdentity
		if err := json.Unmarshal(data, &cfg); err != nil {
			continue
		}
		return cfg
	}
	return apsorcIdentity{}
}

func serviceNameFromApsorc() string {
	cfg := readApsorc()
	if strings.TrimSpace(cfg.ServiceName) != "" {
		return cfg.ServiceName
	}
	return strings.TrimSpace(cfg.Name)
}

// firstNonEmpty returns the first value that is not blank after trimming.
func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}

// identityAttributes are the Apso ids attached to every trace. Deploy env wins
// over .apsorc, so a hosted deploy is authoritative and a forked repo that
// still carries the original's ids is overridden.
func identityAttributes() []attribute.KeyValue {
	cfg := readApsorc()
	var attrs []attribute.KeyValue
	add := func(key string, vals ...string) {
		if v := firstNonEmpty(vals...); v != "" {
			attrs = append(attrs, attribute.String(key, v))
		}
	}
	// APSO_SERVICE_ID is the access-token audience (the stack id), not the service id.
	add("apso.service.id", os.Getenv("SERVICE_ID"), cfg.ServiceID)
	add("apso.workspace.id", os.Getenv("APSO_WORKSPACE_ID"), cfg.WorkspaceID)
	add("deployment.environment", os.Getenv("APSO_ENVIRONMENT"), os.Getenv("ENV"))
	return attrs
}
