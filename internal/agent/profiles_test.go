package agent

import (
	"context"
	"reflect"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynfake "k8s.io/client-go/dynamic/fake"
	kfake "k8s.io/client-go/kubernetes/fake"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// format5 is testConfig as the chart writes it since step 12a: version 5, and no profiles.
var format5 = func() string {
	s := strings.Replace(testConfig, "version: 4\n", "version: 5\n", 1)
	return s[:strings.Index(s, "profiles:")]
}()

func profileObject(name string, spec v1alpha1.ProfileSpec) *v1alpha1.Profile {
	return &v1alpha1.Profile{TypeMeta: metav1.TypeMeta{APIVersion: "angband.io/v1alpha1", Kind: "Profile"},
		ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec}
}

func clients(t *testing.T, config string, profiles ...runtime.Object) (*kfake.Clientset, *dynfake.FakeDynamicClient) {
	t.Helper()
	kc := kfake.NewClientset(&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: ConfigMapName, Namespace: "angband-agents"},
		Data: map[string]string{ConfigKey: config}})
	s := runtime.NewScheme()
	if err := v1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return kc, dynfake.NewSimpleDynamicClientWithCustomListKinds(s, map[schema.GroupVersionResource]string{v1alpha1.ProfileResource: "ProfileList"}, profiles...)
}

func TestFormat5HasNoProfilesInItsConfigMap(t *testing.T) {
	c := mustConfig(t, format5)
	if c.Profiles != nil {
		t.Errorf("profiles: %v", c.Profiles)
	}
	if _, err := ParseConfig(strings.Replace(testConfig, "version: 4\n", "version: 5\n", 1)); err == nil ||
		!strings.Contains(err.Error(), "format version 5 has no profiles: they're Profile objects") {
		t.Errorf("format 5 with profiles: %v", err)
	}
}

func TestLoadConfigReadsTheProfileObjects(t *testing.T) {
	orca := profileObject("orca", v1alpha1.ProfileSpec{Image: "angband/orca:dev", Secrets: []string{"GITHUB_APP_RW"},
		RepoScoped: []string{"GITHUB_APP_RW"}, Hosts: []string{"github.com", "api.github.com"},
		Env:       []v1alpha1.ProfileEnv{{Name: "GH_TOKEN", Placeholder: "ANGBAND_PH_GITHUB_APP_RW"}},
		Workspace: &v1alpha1.ProfileWorkspace{Size: "10Gi"}, Triggers: true})
	mine := profileObject("mine", v1alpha1.ProfileSpec{Hosts: []string{"github.com"},
		DeclaredBy: "a11ce000-0000-4000-8000-000000000001"})
	kc, dyn := clients(t, format5, orca, mine)
	c, err := LoadConfig(context.Background(), kc, dyn, "angband-agents")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]Profile{
		"orca": {Image: "angband/orca:dev", Secrets: []string{"GITHUB_APP_RW"}, RepoScoped: []string{"GITHUB_APP_RW"},
			Hosts: []string{"github.com", "api.github.com"}, Env: map[string]string{"GH_TOKEN": "ANGBAND_PH_GITHUB_APP_RW"},
			Workspace: &ProfileWorkspace{Size: "10Gi"}, Triggers: true},
		"mine": {Secrets: []string{}, Hosts: []string{"github.com"}, DeclaredBy: "a11ce000-0000-4000-8000-000000000001"},
	}
	if !reflect.DeepEqual(c.Profiles, want) {
		t.Errorf("profiles:\n got %+v\nwant %+v", c.Profiles, want)
	}
	if got := c.TriggerProfiles([]string{"ignored"}); !reflect.DeepEqual(got, []string{"orca"}) {
		t.Errorf("trigger profiles: %v, want the objects' that say so", got)
	}
}

func TestLoadConfigWithoutAProfileObject(t *testing.T) {
	kc, dyn := clients(t, format5)
	if _, err := LoadConfig(context.Background(), kc, dyn, "angband-agents"); err == nil || !strings.Contains(err.Error(), "no Profile") {
		t.Errorf("no Profile: %v", err)
	}
}

func TestLoadConfigChecksTheProfileObjects(t *testing.T) {
	// The CRD holds this for an object; the check stays, for a configuration before it.
	bad := profileObject("bad", v1alpha1.ProfileSpec{Hosts: []string{"github.com"}, RepoScoped: []string{"NOT_HELD"}})
	kc, dyn := clients(t, format5, bad)
	if _, err := LoadConfig(context.Background(), kc, dyn, "angband-agents"); err == nil || !strings.Contains(err.Error(), "profile bad") {
		t.Errorf("an invalid Profile: %v", err)
	}
}

func TestAnOlderFormatKeepsItsConfigMapsProfiles(t *testing.T) {
	kc, dyn := clients(t, testConfig, profileObject("ignored", v1alpha1.ProfileSpec{Hosts: []string{"github.com"}}))
	c, err := LoadConfig(context.Background(), kc, dyn, "angband-agents")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Profiles["repo-rw"]; !ok || len(c.Profiles) != 1 {
		t.Errorf("format 4: %v, want the ConfigMap's only", c.Profiles)
	}
	if got := c.TriggerProfiles([]string{"repo-rw"}); !reflect.DeepEqual(got, []string{"repo-rw"}) {
		t.Errorf("format 4's trigger profiles: %v, want the chart's list", got)
	}
}
