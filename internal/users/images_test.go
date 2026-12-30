package users

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kruntime "k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

func TestInspected(t *testing.T) {
	now := time.Now()
	pod := func(phase corev1.PodPhase, age time.Duration, s corev1.ContainerState) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{CreationTimestamp: metav1.NewTime(now.Add(-age))}, Status: corev1.PodStatus{Phase: phase,
			ContainerStatuses: []corev1.ContainerStatus{{ImageID: "docker.io/library/x@sha256:" + strings.Repeat("b", 64), State: s}}}}
	}
	ended := func(reason, msg string) corev1.ContainerState {
		return corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: reason, Message: msg}}
	}
	waiting := func(reason string) corev1.ContainerState {
		return corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: reason, Message: "why"}}
	}
	late := pod(corev1.PodFailed, time.Minute, ended("Error", ""))
	late.Status.Reason = "DeadlineExceeded"
	for name, x := range map[string]struct {
		pod          *corev1.Pod
		reason, says string
	}{
		"ready":             {pod(corev1.PodSucceeded, time.Second, ended("Completed", "contract=2\nharness=claude\n")), ReasonInspected, "claude"},
		"no contract":       {pod(corev1.PodSucceeded, time.Second, ended("Completed", "")), ReasonNotAnAgent, "declares no agent image contract"},
		"no sh":             {pod(corev1.PodFailed, time.Second, ended("StartError", "exec: sh: not found")), ReasonNotAnAgent, "no sh"},
		"pulling":           {pod(corev1.PodPending, time.Minute, waiting("ContainerCreating")), "", ""},
		"a pull that fails": {pod(corev1.PodPending, time.Minute, waiting("ErrImagePull")), "", ""},
		"and again":         {pod(corev1.PodPending, time.Minute, waiting("ImagePullBackOff")), ReasonCantPull, "why"},
		"not on the node":   {pod(corev1.PodPending, time.Second, waiting("ErrImageNeverPull")), ReasonCantPull, "why"},
		"too long":          {late, ReasonNotFinished, "DeadlineExceeded"},
		"never scheduled":   {pod(corev1.PodPending, inspectionTime+time.Minute, corev1.ContainerState{}), ReasonNotFinished, "didn't finish"},
	} {
		v := inspected(x.pod, now)
		if x.reason == "" {
			if v != nil {
				t.Errorf("%s: %+v, want none yet", name, v)
			}
			continue
		}
		if v == nil || v.reason != x.reason || !strings.Contains(v.message, x.says) {
			t.Errorf("%s: %+v, want %s: %s", name, v, x.reason, x.says)
		}
	}
	if v := inspected(pod(corev1.PodSucceeded, time.Second, ended("Completed", "contract=2\nharness=claude\n")), now); v.digest != "sha256:"+strings.Repeat("b", 64) {
		t.Errorf("digest %q", v.digest)
	}
}

// TestImages runs the inspections against a real API server (envtest: no kubelet, so the test says how each pod ended).
func TestImages(t *testing.T) {
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("KUBEBUILDER_ASSETS not set: the envtest tests must run in CI")
		}
		t.Skip("KUBEBUILDER_ASSETS not set (run through the Makefile)")
	}
	_, file, _, _ := runtime.Caller(0)
	env := &envtest.Environment{
		CRDInstallOptions:     envtest.CRDInstallOptions{Paths: []string{filepath.Join(filepath.Dir(file), "..", "..", "deploy", "crds")}},
		ErrorIfCRDPathMissing: true,
	}
	rc, err := env.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = env.Stop() })
	scheme := kruntime.NewScheme()
	_ = clientgoscheme.AddToScheme(scheme)
	_ = v1alpha1.AddToScheme(scheme)
	c, err := client.New(rc, client.Options{Scheme: scheme})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	const ns = "angband-images"
	must(t, c.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}))
	mgr, err := ctrl.NewManager(rc, ctrl.Options{Scheme: scheme, Metrics: metricsserver.Options{BindAddress: "0"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := (&ImageReconciler{Client: mgr.GetClient(), Namespace: ns, PullPolicy: corev1.PullNever, Registries: []string{"docker.io/library"}}).SetupWithManager(mgr); err != nil {
		t.Fatal(err)
	}
	go func() { _ = mgr.Start(ctx) }()

	image := func(short string) *v1alpha1.AgentImage {
		full, err := agent.FullImage(short)
		if err != nil {
			t.Fatal(err)
		}
		return &v1alpha1.AgentImage{ObjectMeta: metav1.ObjectMeta{Name: agent.ImageObjectName(full)}, Spec: v1alpha1.AgentImageSpec{Image: full}}
	}
	ready := func(name, reason string) v1alpha1.AgentImage {
		t.Helper()
		var got v1alpha1.AgentImage
		eventually(t, name+": "+reason, func() bool {
			if c.Get(ctx, types.NamespacedName{Name: name}, &got) != nil {
				return false
			}
			r := meta.FindStatusCondition(got.Status.Conditions, "Ready")
			return r != nil && r.Reason == reason && r.ObservedGeneration == got.Generation
		})
		return got
	}
	end := func(name, message string) {
		t.Helper()
		var pod corev1.Pod
		eventually(t, "a pod for "+name, func() bool {
			return c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &pod) == nil && pod.Status.Phase != corev1.PodSucceeded
		})
		pod.Status = corev1.PodStatus{Phase: corev1.PodSucceeded, ContainerStatuses: []corev1.ContainerStatus{{Name: "inspection", Image: "x", ImageID: "sha256:" + strings.Repeat("c", 64),
			State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", Message: message}}}}}
		must(t, c.Status().Update(ctx, &pod))
	}
	noPod := func(name string) {
		t.Helper()
		eventually(t, "no pod left for "+name, func() bool {
			return client.IgnoreNotFound(c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &corev1.Pod{})) == nil &&
				c.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &corev1.Pod{}) != nil
		})
	}

	a := image("angband-agent-both:dev")
	must(t, c.Create(ctx, a))
	ready(a.Name, ReasonInspecting)
	end(a.Name, "contract=2\nharness=claude\nharness=antigravity\n")
	got := ready(a.Name, ReasonInspected)
	if got.Status.Contract != 2 || !slices.Equal(got.Status.Harnesses, []string{"antigravity", "claude"}) || got.Status.Digest != "sha256:"+strings.Repeat("c", 64) || got.Status.InspectedAt == nil {
		t.Errorf("status %+v", got.Status)
	}
	noPod(a.Name)

	// Asked again: another pod, and what it finds replaces the first.
	now := metav1.Now()
	got.Spec.RequestedAt = &now
	must(t, c.Update(ctx, &got))
	end(a.Name, "contract=1\n")
	if got = ready(a.Name, ReasonNotAnAgent); len(got.Status.Harnesses) != 0 {
		t.Errorf("harnesses of the first inspection stay: %+v", got.Status)
	}
	noPod(a.Name)

	// Its name doesn't change, and is a full one.
	got.Spec.Image = "docker.io/library/other:dev"
	if err := c.Update(ctx, &got); err == nil {
		t.Error("the image of an AgentImage changed")
	}
	for _, bad := range []string{"angband-agent-both:dev", "docker.io/x:1", "ghcr.io/x/y", "ghcr.io/X/y:1", "ghcr.io/x/y:1@sha256:abc"} {
		if err := c.Create(ctx, &v1alpha1.AgentImage{ObjectMeta: metav1.ObjectMeta{Name: "bad"}, Spec: v1alpha1.AgentImageSpec{Image: bad}}); err == nil {
			t.Errorf("%s: taken", bad)
			_ = c.Delete(ctx, &v1alpha1.AgentImage{ObjectMeta: metav1.ObjectMeta{Name: "bad"}})
		}
	}
	// What FullImage makes, the schema takes.
	for _, short := range []string{"cheleb/agent:1", "localhost:5000/a", "registry:5000/a/b_c", "ghcr.io/x/y:V1.0@sha256:" + strings.Repeat("d", 64), "ghcr.io/x/y@sha256:" + strings.Repeat("d", 64)} {
		x := image(short)
		must(t, c.Create(ctx, x))
		// Not docker.io/library: refused with no pod.
		ready(x.Name, ReasonNotAllowed)
		noPod(x.Name)
	}
}
