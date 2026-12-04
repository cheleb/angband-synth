package prereq

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
)

// MonitoringExpect is the included monitoring (deploy/monitoring/README.md): the OpenTelemetry Collector that
// angband-authz pushes to, and kube-prometheus-stack (Prometheus with the OTLP receiver, Alertmanager, the
// operator that loads the chart's PrometheusRule). Another backend replaces all of it: skip this check then.
type MonitoringExpect struct {
	Namespace      string // monitoring
	CollectorLabel string // the collector Deployment's app.kubernetes.io/name
	OperatorLabel  string // the Prometheus operator Deployment's app.kubernetes.io/name
	GrafanaLabel   string // Grafana's Deployment's app.kubernetes.io/name ("" = Grafana isn't checked)
}

// PrometheusGVR and AlertmanagerGVR are the Prometheus operator's resources.
var (
	PrometheusGVR   = schema.GroupVersionResource{Group: "monitoring.coreos.com", Version: "v1", Resource: "prometheuses"}
	AlertmanagerGVR = schema.GroupVersionResource{Group: "monitoring.coreos.com", Version: "v1", Resource: "alertmanagers"}
)

// CheckMonitoring checks the collector, the operator and (if expected) Grafana are ready, and a Prometheus and an
// Alertmanager are Available, without changing anything.
func CheckMonitoring(ctx context.Context, kc kubernetes.Interface, dyn dynamic.Interface, e MonitoringExpect) Report {
	var r Report
	deployments := []struct{ what, label string }{
		{"the OpenTelemetry Collector", e.CollectorLabel},
		{"the Prometheus operator", e.OperatorLabel},
	}
	if e.GrafanaLabel != "" {
		deployments = append(deployments, struct{ what, label string }{"Grafana", e.GrafanaLabel})
	}
	for _, c := range deployments {
		ds, err := kc.AppsV1().Deployments(e.Namespace).List(ctx, metav1.ListOptions{LabelSelector: "app.kubernetes.io/name=" + c.label})
		switch {
		case err != nil:
			r.fail("%s: %v", c.what, err)
		case len(ds.Items) == 0:
			r.fail("%s: no Deployment app.kubernetes.io/name=%s in %s (deploy/monitoring/README.md)", c.what, c.label, e.Namespace)
		case ds.Items[0].Status.ReadyReplicas < 1:
			r.fail("%s (%s): not ready", c.what, ds.Items[0].Name)
		default:
			r.ok("%s ready (%s), version %s", c.what, ds.Items[0].Name, containerTag(&ds.Items[0], c.label))
		}
	}
	for _, c := range []struct {
		kind string
		gvr  schema.GroupVersionResource
	}{{"Prometheus", PrometheusGVR}, {"Alertmanager", AlertmanagerGVR}} {
		l, err := dyn.Resource(c.gvr).Namespace(e.Namespace).List(ctx, metav1.ListOptions{})
		switch {
		case err != nil:
			r.fail("%s: %v (kube-prometheus-stack installed?)", c.kind, err)
		case len(l.Items) == 0:
			r.fail("%s: none in %s (deploy/monitoring/README.md)", c.kind, e.Namespace)
		default:
			o := &l.Items[0]
			if ok, note := condition(o, "Available"); !ok {
				r.fail("%s %s not Available: %s", c.kind, o.GetName(), note)
			} else {
				r.ok("%s %s Available", c.kind, o.GetName())
			}
		}
	}
	return r
}

// condition reports whether the status condition of this type is True, with its message otherwise.
func condition(o *unstructured.Unstructured, typ string) (bool, string) {
	conds, _, _ := unstructured.NestedSlice(o.Object, "status", "conditions")
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if m["type"] == typ {
			msg, _ := m["message"].(string)
			return m["status"] == "True", msg
		}
	}
	return false, "no " + typ + " condition yet"
}
