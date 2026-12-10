package observability

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/plugin/opentelemetry/tracing"
)

func TestIdentityEnvBeatsApsorc(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".apsorc"), []byte(`{"serviceName":"from-file","serviceId":"1","workspaceId":"9"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("OTEL_SERVICE_NAME", "")
	t.Setenv("APP_NAME", "")
	t.Setenv("SERVICE_ID", "")
	t.Setenv("APSO_WORKSPACE_ID", "")
	if got := ServiceName(); got != "from-file" {
		t.Fatalf("service name = %q", got)
	}
	got := map[string]string{}
	for _, kv := range identityAttributes() {
		got[string(kv.Key)] = kv.Value.AsString()
	}
	if got["apso.service.id"] != "1" || got["apso.workspace.id"] != "9" {
		t.Fatalf("from file: %v", got)
	}
	t.Setenv("APSO_SERVICE_ID", "stack-id")
	t.Setenv("SERVICE_ID", "42")
	got = map[string]string{}
	for _, kv := range identityAttributes() {
		got[string(kv.Key)] = kv.Value.AsString()
	}
	if got["apso.service.id"] != "42" {
		t.Fatalf("env should win: %v", got)
	}
}

func TestEnabled(t *testing.T) {
	t.Setenv("OTEL_ENABLED", "")
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "")
	t.Setenv("APSO_TELEMETRY", "")
	if Enabled() {
		t.Fatal("must be off by default")
	}
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", "http://127.0.0.1:4318")
	if !Enabled() {
		t.Fatal("endpoint should enable")
	}
	t.Setenv("APSO_TELEMETRY", "off")
	if Enabled() {
		t.Fatal("APSO_TELEMETRY=off must win")
	}
}

const literal = "alice@example.com"

// runQuery registers the plugin with the options cmd/main.go uses, runs one
// dry-run query on "users" and returns the spans exported through
// newTracerProvider, the builder InitTracing uses.
func runQuery(t *testing.T) []sdktrace.ReadOnlySpan {
	t.Helper()
	mem := tracetest.NewInMemoryExporter()
	tp := newTracerProvider(mem)
	defer tp.Shutdown(context.Background())

	db, err := gorm.Open(postgres.Open("host=localhost user=u password=p dbname=d port=5432 sslmode=disable"),
		&gorm.Config{DryRun: true, DisableAutomaticPing: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Use(tracing.NewPlugin(append(GormPluginOptions(), tracing.WithTracerProvider(tp))...)); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	db.Table("users").Where("email = ?", literal).Find(&rows)
	if err := tp.ForceFlush(context.Background()); err != nil {
		t.Fatal(err)
	}
	spans := mem.GetSpans().Snapshots()
	if len(spans) == 0 {
		t.Fatal("no spans exported")
	}
	return spans
}

func attrs(s sdktrace.ReadOnlySpan) map[string]attribute.Value {
	m := map[string]attribute.Value{}
	for _, kv := range s.Attributes() {
		m[string(kv.Key)] = kv.Value
	}
	return m
}

func assertNoQueryText(t *testing.T, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	for _, s := range spans {
		if v, ok := attrs(s)["db.query.text"]; ok {
			t.Fatalf("span %q has db.query.text %q", s.Name(), v.Emit())
		}
	}
}

func assertQueryTextHasLiteral(t *testing.T, spans []sdktrace.ReadOnlySpan) {
	t.Helper()
	for _, s := range spans {
		if v, ok := attrs(s)["db.query.text"]; ok && strings.Contains(v.Emit(), literal) {
			return
		}
	}
	t.Fatalf("no span has db.query.text containing %q", literal)
}

func TestScenario9_1_QuerySpanHasNoStatementTextByDefault(t *testing.T) {
	t.Setenv("APSO_TRACE_SQL", "")
	spans := runQuery(t)
	assertNoQueryText(t, spans)
	for _, s := range spans {
		for k, v := range attrs(s) {
			if strings.Contains(v.Emit(), literal) {
				t.Fatalf("attribute %s carries the literal: %q", k, v.Emit())
			}
		}
	}
}

func TestScenario9_2_QuerySpanKeepsNameAndTimingByDefault(t *testing.T) {
	t.Setenv("APSO_TRACE_SQL", "")
	s := runQuery(t)[0]
	if s.Name() != "select users" {
		t.Fatalf("span name = %q", s.Name())
	}
	a := attrs(s)
	if a["db.operation.name"].AsString() != "select" {
		t.Fatalf("db.operation.name = %q", a["db.operation.name"].Emit())
	}
	if a["db.collection.name"].AsString() != "users" {
		t.Fatalf("db.collection.name = %q", a["db.collection.name"].Emit())
	}
	if s.EndTime().Before(s.StartTime()) {
		t.Fatal("end time before start time")
	}
}

func TestScenario9_3_TraceSQLTrueRestoresStatementText(t *testing.T) {
	t.Setenv("APSO_TRACE_SQL", "true")
	assertQueryTextHasLiteral(t, runQuery(t))
}

func TestScenario9_4_NonTruthyValueKeepsCaptureOff(t *testing.T) {
	for _, v := range []string{"false", "0", "", "random"} {
		t.Run(v, func(t *testing.T) {
			t.Setenv("APSO_TRACE_SQL", v)
			assertNoQueryText(t, runQuery(t))
		})
	}
}

func TestScenario9_5_LegacyDBStatementIsStripped(t *testing.T) {
	t.Setenv("APSO_TRACE_SQL", "")
	mem := tracetest.NewInMemoryExporter()
	stub := tracetest.SpanStub{Name: "q", Attributes: []attribute.KeyValue{
		attribute.String("db.statement", "SELECT 1"),
		attribute.String("db.system.name", "postgresql"),
	}}.Snapshot()
	if err := newExporter(mem).ExportSpans(context.Background(), []sdktrace.ReadOnlySpan{stub}); err != nil {
		t.Fatal(err)
	}
	a := attrs(mem.GetSpans().Snapshots()[0])
	if _, ok := a["db.statement"]; ok {
		t.Fatal("db.statement not stripped")
	}
	if a["db.system.name"].AsString() != "postgresql" {
		t.Fatalf("db.system.name = %q", a["db.system.name"].Emit())
	}
}

func TestScenario9_6_EveryTruthyValueTurnsCaptureOn(t *testing.T) {
	for _, v := range []string{"1", "yes", "ON", "true"} {
		t.Run(v, func(t *testing.T) {
			t.Setenv("APSO_TRACE_SQL", v)
			assertQueryTextHasLiteral(t, runQuery(t))
		})
	}
}

type recordingExporter struct {
	got []sdktrace.ReadOnlySpan
	err error
}

func (r *recordingExporter) ExportSpans(_ context.Context, s []sdktrace.ReadOnlySpan) error {
	r.got = append(r.got, s...)
	return r.err
}
func (r *recordingExporter) Shutdown(context.Context) error { return r.err }

func TestScenario9_7_RedactingExporterForwardsBatchWithoutChangingOriginals(t *testing.T) {
	t.Setenv("APSO_TRACE_SQL", "")
	inner := &recordingExporter{err: errors.New("collector down")}
	dbSpan := tracetest.SpanStub{Name: "db", Attributes: []attribute.KeyValue{attribute.String("db.query.text", "SELECT 1")}}.Snapshot()
	httpSpan := tracetest.SpanStub{Name: "http", Attributes: []attribute.KeyValue{attribute.String("http.route", "/api/users")}}.Snapshot()
	batch := []sdktrace.ReadOnlySpan{dbSpan, httpSpan}
	exp := newExporter(inner)

	err := exp.ExportSpans(context.Background(), batch)
	if err == nil || err.Error() != "collector down" {
		t.Fatalf("ExportSpans err = %v", err)
	}
	if len(inner.got) != 2 {
		t.Fatalf("inner received %d spans", len(inner.got))
	}
	if attrs(inner.got[1])["http.route"].AsString() != "/api/users" {
		t.Fatal("http.route lost")
	}
	if attrs(batch[0])["db.query.text"].AsString() != "SELECT 1" || attrs(dbSpan)["db.query.text"].AsString() != "SELECT 1" {
		t.Fatal("original span changed")
	}
	if err := exp.Shutdown(context.Background()); err == nil || err.Error() != "collector down" {
		t.Fatalf("Shutdown err = %v", err)
	}
}

func TestScenario9_8_DBErrorTextIsStrippedFromStatusAndEvents(t *testing.T) {
	t.Setenv("APSO_TRACE_SQL", "")
	mem := tracetest.NewInMemoryExporter()
	errText := "duplicate key: Key (email)=(alice@example.com) already exists"
	exc := []sdktrace.Event{{Name: "exception", Attributes: []attribute.KeyValue{
		attribute.String("exception.type", "*pgconn.PgError"),
		attribute.String("exception.message", errText),
	}}}
	db := tracetest.SpanStub{Name: "insert users",
		Attributes: []attribute.KeyValue{attribute.String("db.system.name", "postgresql")},
		Status:     sdktrace.Status{Code: codes.Error, Description: errText},
		Events:     exc,
	}.Snapshot()
	other := tracetest.SpanStub{Name: "http",
		Status: sdktrace.Status{Code: codes.Error, Description: "boom"},
		Events: exc,
	}.Snapshot()
	if err := newExporter(mem).ExportSpans(context.Background(), []sdktrace.ReadOnlySpan{db, other}); err != nil {
		t.Fatal(err)
	}
	got := mem.GetSpans().Snapshots()
	if st := got[0].Status(); st.Code != codes.Error || st.Description != "" {
		t.Fatalf("db status = %+v", st)
	}
	ev := got[0].Events()
	if len(ev) != 1 || len(ev[0].Attributes) != 1 || ev[0].Attributes[0].Key != "exception.type" {
		t.Fatalf("db events = %+v", ev)
	}
	if got[1].Status().Description != "boom" || len(got[1].Events()[0].Attributes) != 2 {
		t.Fatal("non-DB span changed")
	}
	if db.Status().Description != errText || len(db.Events()[0].Attributes) != 2 {
		t.Fatal("original span changed")
	}
}
