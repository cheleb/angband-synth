package agent

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	dynfake "k8s.io/client-go/dynamic/fake"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// The project an agent is told is its repository's organization's, when its credential is the organization's Gemini; none
// is refused in words (step 18d3).
func TestGoogleProject(t *testing.T) {
	install := func(owner, google string) runtime.Object {
		return &v1alpha1.GitHubInstallation{TypeMeta: metav1.TypeMeta{APIVersion: "angband.io/v1alpha1", Kind: "GitHubInstallation"},
			ObjectMeta: metav1.ObjectMeta{Name: owner}, Spec: v1alpha1.GitHubInstallationSpec{Owner: owner, Google: google}}
	}
	project := func(name, location string, observed int64, status metav1.ConditionStatus) runtime.Object {
		return &v1alpha1.GoogleCloudProject{TypeMeta: metav1.TypeMeta{APIVersion: "angband.io/v1alpha1", Kind: "GoogleCloudProject"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 2}, Spec: v1alpha1.GoogleCloudProjectSpec{ProjectID: name + "-id", Location: location},
			Status: v1alpha1.GoogleCloudProjectStatus{Conditions: []metav1.Condition{{Type: "Accepted", Status: status, ObservedGeneration: observed}}}}
	}
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	c := &Client{Links: dynfake.NewSimpleDynamicClient(s,
		install("orga", "ready"), install("orgeu", "eu"), install("orgb", ""), install("orgc", "refused"), install("orgd", "changed"), install("orge", "gone"),
		project("ready", "", 2, metav1.ConditionTrue), project("eu", "eu", 2, metav1.ConditionTrue),
		project("refused", "", 2, metav1.ConditionFalse), project("changed", "", 1, metav1.ConditionTrue))}
	creds := Credentials{
		"gemini": {Default: "personal", Choices: map[string]Credential{
			"personal":  {Secret: "GEMINI_API_KEY", Hosts: []string{"g.example"}},
			"federated": {Secret: "GOOGLE_FEDERATED", Hosts: []string{vertexHost}, ByGrant: true}}},
		"anthropic": {Default: "federated", Choices: map[string]Credential{
			"federated": {Secret: "ANTHROPIC_FEDERATED", Hosts: []string{"api.anthropic.com"}, ByGrant: true}}},
	}
	env := func(owner, choice string) (map[string]string, error) {
		return c.googleEnv(context.Background(), creds, creds.Chosen(map[string]string{"gemini": choice}), owner)
	}
	for owner, want := range map[string][2]string{"OrgA": {"ready-id", "global"}, "orgeu": {"eu-id", "eu"}} {
		if got, err := env(owner, "federated"); err != nil || got["GOOGLE_CLOUD_PROJECT"] != want[0] || got["GOOGLE_CLOUD_LOCATION"] != want[1] {
			t.Errorf("%s: %v (%v), want %v", owner, got, err, want)
		}
	}
	// A person's own key needs no project, whatever the organization has.
	for _, owner := range []string{"orga", "orgb", "nowhere"} {
		if got, err := env(owner, ""); err != nil || got != nil {
			t.Errorf("%s, a personal key: %v (%v), want nothing", owner, got, err)
		}
	}
	for owner, want := range map[string]string{
		"orgb":    "orgb is linked to no Google Cloud project",
		"orgc":    "project refused, which isn't ready",
		"orgd":    "project changed, which isn't ready",
		"orge":    "project gone, which isn't ready",
		"nowhere": "Angband isn't installed on nowhere",
	} {
		_, err := env(owner, "federated")
		if r, ok := RefusalOf(err); !ok || r.Kind != Refused || !strings.Contains(r.Msg, want) || !strings.Contains(r.Msg, "use your own (--credential gemini=personal)") {
			t.Errorf("%s: %v, want a refusal with %q", owner, err, want)
		}
	}
}

func TestProjectInPod(t *testing.T) {
	c := mustConfig(t, testConfig)
	value := func(s Spec, name string) string {
		set, err := StatefulSet(c, s)
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range set.Spec.Template.Spec.Containers[0].Env {
			if e.Name == name {
				return e.Value
			}
		}
		return ""
	}
	s := spec()
	if got := value(s, "GOOGLE_CLOUD_PROJECT"); got != "" {
		t.Errorf("no project: %q", got)
	}
	s.Project = map[string]string{"GOOGLE_CLOUD_PROJECT": "acme-gemini"}
	if got := value(s, "GOOGLE_CLOUD_PROJECT"); got != "acme-gemini" {
		t.Errorf("the project: %q", got)
	}
}
