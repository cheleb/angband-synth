package authz

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	otellog "go.opentelemetry.io/otel/log"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// memExporter keeps exported records; block makes Export hang (a stalled collector).
type memExporter struct {
	mu      sync.Mutex
	records []sdklog.Record
	block   chan struct{}
}

func (m *memExporter) Export(ctx context.Context, rs []sdklog.Record) error {
	if m.block != nil {
		select {
		case <-m.block:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range rs {
		m.records = append(m.records, r.Clone())
	}
	return nil
}
func (m *memExporter) Shutdown(context.Context) error   { return nil }
func (m *memExporter) ForceFlush(context.Context) error { return nil }

func (m *memExporter) all() []sdklog.Record {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]sdklog.Record{}, m.records...)
}

// flat turns an OTLP record's attributes into strings, groups as "group.key" (what the bridge sends as maps).
func flat(r sdklog.Record) map[string]string {
	out := map[string]string{}
	var walk func(prefix string, kv attribute.KeyValue)
	walk = func(prefix string, kv attribute.KeyValue) {
		if kv.Value.Type() == attribute.MAP {
			for _, sub := range kv.Value.AsMap() {
				walk(prefix+string(kv.Key)+".", sub)
			}
			return
		}
		out[prefix+string(kv.Key)] = kv.Value.String()
	}
	r.WalkAttributes(func(kv attribute.KeyValue) bool { walk("", kv); return true })
	return out
}

// flatJSON does the same for a JSON line (minus time, level and msg).
func flatJSON(t *testing.T, line []byte) map[string]string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(line, &m); err != nil {
		t.Fatalf("not JSON: %s", line)
	}
	out := map[string]string{}
	var walk func(prefix string, v map[string]any)
	walk = func(prefix string, v map[string]any) {
		for k, x := range v {
			if sub, ok := x.(map[string]any); ok {
				walk(prefix+k+".", sub)
				continue
			}
			b, _ := json.Marshal(x)
			out[prefix+k] = string(bytes.Trim(b, `"`))
		}
	}
	walk("", m)
	delete(out, "time")
	delete(out, "level")
	delete(out, "msg")
	return out
}

func exportTo(t *testing.T, exp sdklog.Exporter) (*slog.Logger, *bytes.Buffer, func()) {
	t.Helper()
	var stdout bytes.Buffer
	h := NewLogHandler(slog.NewJSONHandler(&stdout, nil))
	stop, err := startLogExport(LogExportConfig{Endpoint: "test", Replica: "pod-1", Handler: h}, exp)
	if err != nil {
		t.Fatal(err)
	}
	stdout.Reset() // drop the "logs: exporting" line
	return slog.New(h), &stdout, func() { _ = stop(context.Background()) }
}

// The same record on both sides: an exported record holds exactly what the stdout line holds, with the logger's
// attributes and groups, the level and the message.
func TestLogExportSameRecord(t *testing.T) {
	exp := &memExporter{}
	log, stdout, stop := exportTo(t, exp)
	log.With("agent", "spike-1").WithGroup("req").Warn("deny", "host", "api.github.com", "code", DenyNoGrant, "n", 3)
	stop() // flushes

	recs := exp.all()
	if len(recs) != 1 {
		t.Fatalf("exported %d records, want 1", len(recs))
	}
	r := recs[0]
	if r.Body().AsString() != "deny" || r.Severity() != otellog.SeverityWarn {
		t.Fatalf("body %q severity %v", r.Body().AsString(), r.Severity())
	}
	got, want := flat(r), flatJSON(t, stdout.Bytes())
	if len(got) != len(want) {
		t.Fatalf("attributes differ:\n otlp   %v\n stdout %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s: otlp %q, stdout %q", k, got[k], v)
		}
	}
	if want["agent"] != "spike-1" || want["req.host"] != "api.github.com" {
		t.Fatalf("unexpected stdout line: %s", stdout.Bytes())
	}
}

// Without export, stdout only; after shutdown, stdout only again.
func TestLogExportOffAndStop(t *testing.T) {
	var stdout bytes.Buffer
	h := NewLogHandler(slog.NewJSONHandler(&stdout, nil))
	stop, err := SetupLogExport(context.Background(), LogExportConfig{Handler: h}) // no endpoint
	if err != nil {
		t.Fatal(err)
	}
	slog.New(h).Info("hello")
	if err := stop(context.Background()); err != nil || !bytes.Contains(stdout.Bytes(), []byte(`"msg":"hello"`)) {
		t.Fatalf("stdout %q err %v", stdout.String(), err)
	}

	exp := &memExporter{}
	log, stdout2, stopExp := exportTo(t, exp)
	stopExp()
	log.Info("after")
	if len(exp.all()) != 0 || !bytes.Contains(stdout2.Bytes(), []byte(`"msg":"after"`)) {
		t.Fatalf("after shutdown: exported %d, stdout %q", len(exp.all()), stdout2.String())
	}
}

// A stalled collector never slows logging (so never a check): the batch queue is bounded and drops.
func TestLogExportStalledCollector(t *testing.T) {
	exp := &memExporter{block: make(chan struct{})}
	log, stdout, stop := exportTo(t, exp)
	start := time.Now()
	for i := 0; i < 20000; i++ {
		log.Info("allow", "i", i)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("20000 log calls took %v with the collector stalled", d)
	}
	if n := bytes.Count(stdout.Bytes(), []byte("\n")); n != 20000 {
		t.Fatalf("stdout has %d lines, want every one (20000)", n)
	}
	close(exp.block)
	stop()
}

// The logged path never carries the query string (a token in ?access_token=… would otherwise be logged).
func TestLogPath(t *testing.T) {
	for in, want := range map[string]string{
		"/repos/a/b":                     "/repos/a/b",
		"/status/200?probe=q1":           "/status/200",
		"/x?access_token=ghp_SECRET&y=1": "/x",
		"/?":                             "/",
		"":                               "",
		"/a/b%3Fnot-a-query":             "/a/b%3Fnot-a-query",
	} {
		if got := logPath(in); got != want {
			t.Errorf("logPath(%q) = %q, want %q", in, got, want)
		}
	}
}
