package prereq

import (
	"context"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/kubernetes/fake"
)

var monitoringExpect = MonitoringExpect{Namespace: "monitoring", CollectorLabel: "opentelemetry-collector",
	OperatorLabel: "kube-prometheus-stack-prometheus-operator"}

func labelled(d *appsv1.Deployment, name string) *appsv1.Deployment {
	d.Namespace, d.Labels = "monitoring", map[string]string{"app.kubernetes.io/name": name}
	return d
}

func monCR(kind, name string, available bool) *unstructured.Unstructured {
	s := "True"
	if !available {
		s = "False"
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "monitoring.coreos.com/v1", "kind": kind,
		"metadata": map[string]any{"name": name, "namespace": "monitoring"},
		"status": map[string]any{"conditions": []any{
			map[string]any{"type": "Reconciled", "status": "True"},
			map[string]any{"type": "Available", "status": s, "message": "test says no"},
		}},
	}}
}

func monDyn(objs ...runtime.Object) *dynfake.FakeDynamicClient {
	return dynfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), map[schema.GroupVersionResource]string{
		PrometheusGVR: "PrometheusList", AlertmanagerGVR: "AlertmanagerList",
	}, objs...)
}

func TestCheckMonitoring(t *testing.T) {
	collector := func(ready int32) runtime.Object {
		return labelled(deploy("otel-collector-opentelemetry-collector", "otel/opentelemetry-collector-k8s:0.166.0", ready), "opentelemetry-collector")
	}
	operator := func(ready int32) runtime.Object {
		return labelled(deploy("kube-prometheus-stack-operator", "quay.io/prometheus-operator/prometheus-operator:v0.95.2", ready), "kube-prometheus-stack-prometheus-operator")
	}
	for name, c := range map[string]struct {
		kube    []runtime.Object
		dyn     []runtime.Object
		problem string
	}{
		"healthy": {kube: []runtime.Object{collector(1), operator(1)},
			dyn: []runtime.Object{monCR("Prometheus", "p", true), monCR("Alertmanager", "a", true)}},
		"no collector": {kube: []runtime.Object{operator(1)},
			dyn: []runtime.Object{monCR("Prometheus", "p", true), monCR("Alertmanager", "a", true)}, problem: "OpenTelemetry Collector: no Deployment"},
		"collector not ready": {kube: []runtime.Object{collector(0), operator(1)},
			dyn: []runtime.Object{monCR("Prometheus", "p", true), monCR("Alertmanager", "a", true)}, problem: "not ready"},
		"prometheus not available": {kube: []runtime.Object{collector(1), operator(1)},
			dyn: []runtime.Object{monCR("Prometheus", "p", false), monCR("Alertmanager", "a", true)}, problem: "Prometheus p not Available"},
		"no alertmanager": {kube: []runtime.Object{collector(1), operator(1)},
			dyn: []runtime.Object{monCR("Prometheus", "p", true)}, problem: "Alertmanager: none"},
	} {
		t.Run(name, func(t *testing.T) {
			r := CheckMonitoring(context.Background(), fake.NewSimpleClientset(c.kube...), monDyn(c.dyn...), monitoringExpect)
			got := strings.Join(r.Problems, "; ")
			switch {
			case c.problem == "" && len(r.Problems) > 0:
				t.Fatalf("problems: %s", got)
			case c.problem != "" && !strings.Contains(got, c.problem):
				t.Fatalf("want a problem containing %q, got %q (ok: %v)", c.problem, got, r.OK)
			case c.problem == "" && len(r.OK) != 4:
				t.Fatalf("want 4 OK lines, got %v", r.OK)
			}
		})
	}
}
