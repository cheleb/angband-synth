package authz

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// useTestMeter routes the instruments to an in-memory reader for this test.
func useTestMeter(t *testing.T) (*sdkmetric.ManualReader, *sdkmetric.MeterProvider) {
	t.Helper()
	r := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(r))
	prev := current.Load()
	current.Store(newInstruments(mp.Meter(meterName)))
	t.Cleanup(func() { current.Store(prev) })
	return r, mp
}

type point struct {
	attrs map[string]string
	value float64 // a sum, a gauge, or a histogram's count
}

func collect(t *testing.T, r *sdkmetric.ManualReader) map[string][]point {
	t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	attrs := func(s attribute.Set) map[string]string {
		m := map[string]string{}
		for _, kv := range s.ToSlice() {
			m[string(kv.Key)] = kv.Value.String()
		}
		return m
	}
	out := map[string][]point{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			switch d := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, p := range d.DataPoints {
					out[m.Name] = append(out[m.Name], point{attrs(p.Attributes), float64(p.Value)})
				}
			case metricdata.Gauge[int64]:
				for _, p := range d.DataPoints {
					out[m.Name] = append(out[m.Name], point{attrs(p.Attributes), float64(p.Value)})
				}
			case metricdata.Histogram[float64]:
				for _, p := range d.DataPoints {
					out[m.Name] = append(out[m.Name], point{attrs(p.Attributes), float64(p.Count)})
				}
			default:
				t.Fatalf("%s: unexpected data type %T", m.Name, m.Data)
			}
		}
	}
	return out
}

// value returns the point of a metric with exactly these attributes (0 if absent).
func value(pts []point, want map[string]string) float64 {
	for _, p := range pts {
		if fmt.Sprint(p.attrs) == fmt.Sprint(want) {
			return p.value
		}
	}
	return 0
}

// Decisions are counted by fixed reason codes, leaks by secret; nothing else (no host, agent, value) is recorded.
func TestDecisionMetrics(t *testing.T) {
	r, _ := useTestMeter(t)
	f, err := parseFixture(grantsYAML, values, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, c := range []struct {
		agent, host, header string
	}{
		{"spike-1", "api.github.com", "Bearer ANGBAND_PH_GITHUB_TOKEN"}, // allow
		{"spike-1", "api.github.com", "Bearer ANGBAND_PH_GITHUB_TOKEN"}, // allow
		{"spike-1", "example.com", ""},                                  // host not allowed
		{"spike-2", "api.github.com", ""},                               // no grant
		{"spike-1", "httpbin.org", "Bearer ANGBAND_PH_GITHUB_TOKEN"},    // leak: wrong host
		{"spike-3", "api.github.com", "Bearer ANGBAND_PH_GITHUB_TOKEN"}, // leak: not granted
		{"spike-1", "api.github.com", "Bearer ANGBAND_PH_NOPE"},         // leak: unknown placeholder
	} {
		h := map[string]string{}
		if c.header != "" {
			h["authorization"] = c.header
		}
		recordDecision(ctx, f.auth(c.agent, c.host, h))
	}
	m := collect(t, r)
	for _, w := range []struct {
		decision, reason string
		n                float64
	}{
		{"allow", "", 2},
		{"deny", DenyHostNotAllowed, 1},
		{"deny", DenyNoGrant, 1},
		{"deny", DenySecretWrongHost, 1},
		{"deny", DenySecretNotGranted, 1},
		{"deny", DenyUnknownPlaceholder, 1},
	} {
		if got := value(m["angband.authz.decisions"], map[string]string{"decision": w.decision, "reason": w.reason}); got != w.n {
			t.Errorf("decisions{%s,%s} = %v, want %v", w.decision, w.reason, got, w.n)
		}
	}
	for _, w := range []struct {
		secret, reason string
	}{
		{"GITHUB_TOKEN", DenySecretWrongHost},
		{"GITHUB_TOKEN", DenySecretNotGranted},
		{"unknown", DenyUnknownPlaceholder},
	} {
		if got := value(m["angband.authz.leaks"], map[string]string{"secret": w.secret, "reason": w.reason}); got != 1 {
			t.Errorf("leaks{%s,%s} = %v, want 1", w.secret, w.reason, got)
		}
	}

	// Nothing identifying in any attribute: values, placeholders, hosts, agents.
	for name, pts := range m {
		for _, p := range pts {
			for k, v := range p.attrs {
				for _, bad := range []string{real, "ANGBAND_PH", "github.com", "httpbin", "example.com", "spike-"} {
					if strings.Contains(v, bad) {
						t.Errorf("%s: attribute %s=%q contains %q", name, k, v, bad)
					}
				}
			}
		}
	}
}

// Every deny path carries a code: an empty one would merge reasons in the metrics.
func TestEveryDenyHasACode(t *testing.T) {
	f, err := parseFixture(grantsYAML, values, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	expired := *f.grants["spike-1"]
	expired.Spec.ExpiresAt = &past
	bad := AgentGrant{Name: "spike-9", Spec: AgentGrantSpec{Secrets: []string{"NOPE"}}}
	ds := []Decision{
		Authorize(nil, nil, time.Now(), "spike-1", "x", nil),
		Authorize(f.p, nil, time.Now(), "", "x", nil),
		Authorize(f.p, nil, time.Now(), "spike-2", "x", nil),
		Authorize(f.p, &bad, time.Now(), "spike-9", "x", nil),
		Authorize(f.p, &expired, time.Now(), "spike-1", "api.github.com", nil),
		f.auth("spike-1", "example.com", nil),
		f.auth("spike-1", "api.github.com", map[string]string{"x-other": "ANGBAND_PH_GITHUB_TOKEN"}),
	}
	want := []string{DenyNoPolicy, DenyUnknownCaller, DenyNoGrant, DenyGrantNotAccepted, DenyGrantExpired, DenyHostNotAllowed, DenySecretWrongHeader}
	for i, d := range ds {
		if d.Allow || d.Code != want[i] {
			t.Errorf("case %d: allow=%v code=%q (%s), want deny %q", i, d.Allow, d.Code, d.Reason, want[i])
		}
	}
}

// The token cache counts hits and misses; each mint is counted and timed, failures too.
func TestMintMetrics(t *testing.T) {
	r, _ := useTestMeter(t)
	fail := true
	c := &tokenCache{name: "S", kind: "github-app", msg: "minted", log: quiet(), now: time.Now,
		fetch: func(context.Context) (string, time.Duration, []any, error) {
			if fail {
				return "", 0, nil, errors.New("HTTP 401")
			}
			return "tok", time.Hour, nil, nil
		}}
	ctx := context.Background()
	if _, err := c.Value(ctx); err == nil {
		t.Fatal("want the mint error")
	}
	fail = false
	for range 3 {
		if _, err := c.Value(ctx); err != nil {
			t.Fatal(err)
		}
	}
	m := collect(t, r)
	src := func(kv ...string) map[string]string {
		w := map[string]string{"source": "github-app"}
		for i := 0; i < len(kv); i += 2 {
			w[kv[i]] = kv[i+1]
		}
		return w
	}
	for _, w := range []struct {
		metric string
		attrs  map[string]string
		n      float64
	}{
		{"angband.authz.mints", src("result", "error"), 1},
		{"angband.authz.mints", src("result", "ok"), 1},
		{"angband.authz.mint.duration", src("result", "ok"), 1},
		{"angband.authz.token_cache", src("result", "miss"), 2},
		{"angband.authz.token_cache", src("result", "hit"), 2},
	} {
		if got := value(m[w.metric], w.attrs); got != w.n {
			t.Errorf("%s%v = %v, want %v", w.metric, w.attrs, got, w.n)
		}
	}
}

// The gauges: grants by state, and the heartbeat.
func TestGauges(t *testing.T) {
	r, mp := useTestMeter(t)
	f, err := parseFixture(grantsYAML, values, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour)
	expired := *f.grants["spike-3"]
	expired.Spec.ExpiresAt = &past
	grants := []*AgentGrant{f.grants["spike-1"], &expired, {Name: "bad", Spec: AgentGrantSpec{Secrets: []string{"NOPE"}}}}
	up := true
	if err := registerGauges(mp.Meter(meterName), func() GrantCounts { return countGrants(f.p, grants, time.Now()) },
		func() bool { return up }); err != nil {
		t.Fatal(err)
	}
	m := collect(t, r)
	for state, n := range map[string]float64{"accepted": 1, "expired": 1, "rejected": 1} {
		if got := value(m["angband.authz.grants"], map[string]string{"state": state}); got != n {
			t.Errorf("grants{%s} = %v, want %v", state, got, n)
		}
	}
	if got := value(m["angband.authz.up"], map[string]string{}); got != 1 {
		t.Errorf("up = %v while serving, want 1", got)
	}
	up = false
	if got := value(collect(t, r)["angband.authz.up"], map[string]string{}); got != 0 {
		t.Errorf("up = %v while stopping, want 0", got)
	}
}

// The series the alerts watch exist at zero as soon as the catalog loads, so the first leak or failure is an increase.
func TestInitSeries(t *testing.T) {
	r, _ := useTestMeter(t)
	f, err := parseFixture(grantsYAML, values, Sources{})
	if err != nil {
		t.Fatal(err)
	}
	f.p.Secrets = append(f.p.Secrets, &Secret{Name: "APP", Kind: "github-app"})
	initSeries(f.p)
	m := collect(t, r)
	for _, sec := range []string{"GITHUB_TOKEN", "APP"} {
		for _, code := range leakCodes {
			if !hasPoint(m["angband.authz.leaks"], map[string]string{"secret": sec, "reason": code}) {
				t.Errorf("no zero series for leaks{%s,%s}", sec, code)
			}
		}
	}
	if !hasPoint(m["angband.authz.leaks"], map[string]string{"secret": "unknown", "reason": DenyUnknownPlaceholder}) {
		t.Error("no zero series for unknown placeholders")
	}
	for _, res := range []string{"ok", "error"} {
		if !hasPoint(m["angband.authz.mints"], map[string]string{"source": "github-app", "result": res}) {
			t.Errorf("no zero series for mints{github-app,%s}", res)
		}
	}
	if hasPoint(m["angband.authz.mints"], map[string]string{"source": "file", "result": "ok"}) {
		t.Error("file secrets don't mint: no series for them")
	}
	for name, pts := range m {
		for _, p := range pts {
			if p.value != 0 {
				t.Errorf("%s%v = %v, want 0", name, p.attrs, p.value)
			}
		}
	}
}

func hasPoint(pts []point, want map[string]string) bool {
	for _, p := range pts {
		if fmt.Sprint(p.attrs) == fmt.Sprint(want) {
			return true
		}
	}
	return false
}
