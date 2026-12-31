package agent

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kfake "k8s.io/client-go/kubernetes/fake"

	corev1 "k8s.io/api/core/v1"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// format7 is format6 with the rule on images, on.
var format7 = strings.Replace(format6, "version: 6\n", "version: 7\nimages: {enforce: true}\n", 1)

func listedImage(t *testing.T, image string, st metav1.ConditionStatus, message string, harnesses ...string) *v1alpha1.AgentImage {
	t.Helper()
	full, err := FullImage(image)
	if err != nil {
		t.Fatal(err)
	}
	return &v1alpha1.AgentImage{TypeMeta: metav1.TypeMeta{APIVersion: "angband.io/v1alpha1", Kind: "AgentImage"}, ObjectMeta: metav1.ObjectMeta{Name: ImageObjectName(full), Generation: 2},
		Spec: v1alpha1.AgentImageSpec{Image: full}, Status: v1alpha1.AgentImageStatus{Harnesses: harnesses,
			Conditions: []metav1.Condition{{Type: "Ready", Status: st, Message: message, ObservedGeneration: 2}}}}
}

func TestCheckImage(t *testing.T) {
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	again := listedImage(t, "again:1", metav1.ConditionTrue, "", "claude")
	again.Generation = 3 // asked again, not inspected yet
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(s, map[schema.GroupVersionResource]string{v1alpha1.AgentImageResource: "AgentImageList"},
		listedImage(t, "example.org/agent:1", metav1.ConditionTrue, "", "claude"), listedImage(t, "both:dev", metav1.ConditionTrue, "", "claude", "other"),
		listedImage(t, "old:1", metav1.ConditionFalse, "it names no harness"), listedImage(t, "new:1", metav1.ConditionUnknown, ""), again)
	c := mustConfig(t, format7)
	for name, x := range map[string]struct {
		p    Profile
		want string // the refusal; "" for none
		kind RefusalKind
	}{
		"the cluster's own":        {Profile{}, "", 0},
		"another name of a listed": {Profile{Image: "docker.io/library/both:dev", Harness: "other"}, "", 0},
		"its short one":            {Profile{Image: "both:dev"}, "", 0},
		"not listed":               {Profile{Image: "nobody:1"}, "angband images add docker.io/library/nobody:1", Invalid},
		"another tag":              {Profile{Image: "both:prod"}, "isn't one agents may run", Invalid},
		"its harness's, unlisted":  {Profile{Harness: "other"}, "example.org/other:1 isn't one", Invalid},
		"not that harness":         {Profile{Image: "example.org/agent:1", Harness: "other"}, "hasn't the harness other: it has claude", Invalid},
		"refused":                  {Profile{Image: "old:1"}, "can't run agents: it names no harness", Invalid},
		"being inspected":          {Profile{Image: "new:1"}, "still being inspected", Unavailable},
		"inspected again":          {Profile{Image: "again:1"}, "still being inspected", Unavailable},
	} {
		err := c.CheckImage(context.Background(), dyn, x.p)
		if x.want == "" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if r, ok := RefusalOf(err); !ok || r.Kind != x.kind || !strings.Contains(r.Msg, x.want) {
			t.Errorf("%s: %v, want %q", name, err, x.want)
		}
	}
	if err := mustConfig(t, format6).CheckImage(context.Background(), nil, Profile{Image: "nobody:1"}); err != nil {
		t.Errorf("where nothing enforces it: %v", err)
	}
	if _, err := ParseConfig(strings.Replace(format7, "version: 7", "version: 6", 1)); err == nil {
		t.Error("the rule on images in format 6: taken")
	}
}

// A run on an image that isn't listed leaves nothing behind: no grant, no Job.
func TestStartRunChecksTheImage(t *testing.T) {
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	dyn := dynfake.NewSimpleDynamicClientWithCustomListKinds(s, map[schema.GroupVersionResource]string{v1alpha1.AgentImageResource: "AgentImageList",
		v1alpha1.ProfileResource: "ProfileList"}, profileObject("repo-rw", v1alpha1.ProfileSpec{Hosts: []string{"github.com"}}))
	kc := kfake.NewClientset(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: ConfigMapName, Namespace: "ns"}, Data: map[string]string{ConfigKey: format7}})
	c := &Client{KC: kc, Dyn: dyn, Namespace: "ns"}
	_, err := c.StartRun(context.Background(), RunOptions{Owner: "o", Repo: "r", Command: []string{"true"}})
	if r, ok := RefusalOf(err); !ok || !strings.Contains(r.Msg, "example.org/agent:1 isn't one") {
		t.Errorf("a run: %v", err)
	}
	if err := c.Up(context.Background(), UpOptions{Owner: "o", Repo: "r"}); err == nil {
		t.Error("an agent: started")
	}
	for _, a := range dyn.Actions() {
		if a.GetVerb() != "list" && a.GetVerb() != "get" {
			t.Errorf("wrote: %v", a)
		}
	}
}

// A profile reaches no provider that only another harness has credentials for.
func TestForeignHosts(t *testing.T) {
	c := mustConfig(t, format6)
	for _, x := range []struct {
		harness, host string
		ok            bool
	}{
		{"", "github.com", true}, {"", "api.anthropic.com", true}, {"", "generativelanguage.googleapis.com", false},
		{"other", "api.anthropic.com", false}, {"other", "generativelanguage.googleapis.com", true}, {"bare", "api.anthropic.com", false},
	} {
		err := c.CheckProfile(Profile{Harness: x.harness, Image: "x:1", Hosts: []string{x.host}})
		if (err == nil) != x.ok || err != nil && !strings.Contains(err.Error(), "doesn't use") {
			t.Errorf("%q on %s: %v", x.harness, x.host, err)
		}
	}
}
