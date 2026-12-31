package controller

import (
	"context"
	"maps"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kfake "k8s.io/client-go/kubernetes/fake"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// A run's credentials are its profile's harness's, as the profile says at that time, and the labeller's preference for
// another harness's isn't used (plans/profile-harness.md).
func TestRunCredentialsAreTheHarnesss(t *testing.T) {
	const ns = "angband-u-a11ce000-0000-4000-8000-000000000001"
	config := `
version: 6
image: example.org/agent:1
imagePullPolicy: IfNotPresent
caBundle: angband-ca
gateway: {namespace: angband-egress, name: angband-egress}
hosts: [github.com]
authz: {namespace: angband-egress, labels: {app: angband-authz}}
forge: https://github.com
git: {name: a, email: a@example.org}
workspace: {size: 1Gi}
credentials:
  anthropic: {default: personal, choices: {personal: {secret: CLAUDE_OAUTH, env: {T: ANGBAND_PH_CLAUDE_OAUTH}, hosts: [api.anthropic.com]}}}
  gemini: {default: personal, choices: {personal: {secret: GEMINI_API_KEY, env: {G: ANGBAND_PH_GEMINI_API_KEY}, hosts: [g.example]}}}
harnesses:
  claude: {credentials: [anthropic]}
  other: {image: "example.org/other:1", credentials: [gemini]}
`
	profile := func(name, harness string) runtime.Object {
		return &v1alpha1.Profile{TypeMeta: metav1.TypeMeta{APIVersion: "angband.io/v1alpha1", Kind: "Profile"},
			ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: v1alpha1.ProfileSpec{Harness: harness, Hosts: []string{"github.com"}}}
	}
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	k := &KubeRuns{Agents: &agent.Client{Namespace: "angband-agents",
		KC: kfake.NewClientset(
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: agent.ConfigMapName, Namespace: ns}, Data: map[string]string{agent.ConfigKey: config}},
			&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: agent.UserConfigMapName, Namespace: ns}, Data: map[string]string{"anthropic": "personal"}}),
		Dyn: dynfake.NewSimpleDynamicClientWithCustomListKinds(s, map[schema.GroupVersionResource]string{v1alpha1.ProfileResource: "ProfileList", v1alpha1.AgentImageResource: "AgentImageList"},
			profile("repo-rw", ""), profile("other", "other"), profile("gone", "gone"))}}
	for name, want := range map[string]struct{ provider, prefs string }{
		"":      {"anthropic", "anthropic"}, // the default profile
		"other": {"gemini", ""},
	} {
		creds, prefs, err := k.Credentials(context.Background(), ns, name)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(slices.Sorted(maps.Keys(creds)), ","); got != want.provider {
			t.Errorf("%q: credentials of %s, want %s's", name, got, want.provider)
		}
		if got := strings.Join(slices.Sorted(maps.Keys(prefs)), ","); got != want.prefs {
			t.Errorf("%q: preferences for %q, want %q", name, got, want.prefs)
		}
	}
	for _, name := range []string{"gone", "never-was"} {
		if _, _, err := k.Credentials(context.Background(), ns, name); err == nil {
			t.Errorf("%s: accepted", name)
		} else if _, ok := agent.RefusalOf(err); !ok {
			t.Errorf("%s: %v, not a refusal: it would be tried again for ever", name, err)
		}
	}
	// Where only listed images run, a label on one that isn't is refused on the issue, not tried again for ever.
	cms := k.Agents.KC.CoreV1().ConfigMaps(ns)
	cm, err := cms.Get(context.Background(), agent.ConfigMapName, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	cm.Data[agent.ConfigKey] = strings.Replace(config, "version: 6", "version: 7\nimages: {enforce: true}", 1)
	if _, err := cms.Update(context.Background(), cm, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	_, _, err = k.Credentials(context.Background(), ns, "")
	if r, ok := agent.RefusalOf(err); !ok || r.Kind == agent.Unavailable || !strings.Contains(r.Msg, "isn't one agents may run") {
		t.Errorf("an image that isn't listed: %v", err)
	}
}
