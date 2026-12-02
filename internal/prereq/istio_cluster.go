package prereq

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// IstioCluster says where istiod and its mesh settings are.
type IstioCluster struct {
	Namespace string // istiod's namespace
	Istiod    string // its Deployment (istiod-<revision> for a revision)
	ConfigMap string // the mesh settings (istio-<revision> for a revision)
}

// CheckIstio checks that istiod is running and that its mesh settings are what Angband needs.
func CheckIstio(ctx context.Context, kc kubernetes.Interface, c IstioCluster, e IstioExpect) Report {
	var r Report
	d, err := kc.AppsV1().Deployments(c.Namespace).Get(ctx, c.Istiod, metav1.GetOptions{})
	switch {
	case err != nil:
		r.fail("istiod: %v", err)
	case d.Status.ReadyReplicas < 1:
		r.fail("istiod: %d ready replicas", d.Status.ReadyReplicas)
	default:
		r.ok("istiod ready (%d replicas), version %s", d.Status.ReadyReplicas, imageTag(d))
	}
	cm, err := kc.CoreV1().ConfigMaps(c.Namespace).Get(ctx, c.ConfigMap, metav1.GetOptions{})
	if err != nil {
		r.fail("mesh settings: %v", err)
		return r
	}
	r.addMesh([]byte(cm.Data["mesh"]), e)
	return r
}

// addMesh adds the mesh settings checks (CheckMesh) to the report.
func (r *Report) addMesh(mesh []byte, e IstioExpect) {
	p := CheckMesh(mesh, e)
	if len(p) == 0 {
		r.ok("mesh settings: provider %s → %s:%d, access log on", e.Provider, e.Service, e.Port)
	}
	r.Problems = append(r.Problems, p...)
}

// MeshReport checks a mesh settings file, with no cluster access.
func MeshReport(mesh []byte, e IstioExpect) Report {
	var r Report
	r.addMesh(mesh, e)
	return r
}
