package agent

import (
	"context"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// TestUserCredentials (7g decision 15): a user's angband-user ConfigMap picks their default credential; none, or one
// they may not read, picks nothing; a choice the cluster doesn't have is refused, naming the ConfigMap.
func TestUserCredentials(t *testing.T) {
	cs := mustConfig(t, testConfig).Credentials
	ctx := context.Background()
	pref := func(data map[string]string) *corev1.ConfigMap {
		return &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: UserConfigMapName, Namespace: "angband-u-x"}, Data: data}
	}
	got, err := UserCredentials(ctx, fake.NewClientset(pref(map[string]string{"anthropic": "personal", "theme": "dark"})), "angband-u-x", cs)
	if err != nil || len(got) != 1 || got["anthropic"] != "personal" {
		t.Errorf("a preference: %v, %v", got, err)
	}
	if got, err := UserCredentials(ctx, fake.NewClientset(), "angband-u-x", cs); err != nil || len(got) != 0 {
		t.Errorf("no ConfigMap: %v, %v", got, err)
	}
	forbidden := fake.NewClientset()
	forbidden.PrependReactor("get", "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, UserConfigMapName, nil)
	})
	if got, err := UserCredentials(ctx, forbidden, "angband-agents", cs); err != nil || len(got) != 0 {
		t.Errorf("not readable (the shared namespace): %v, %v", got, err)
	}
	if _, err := UserCredentials(ctx, fake.NewClientset(pref(map[string]string{"anthropic": "sso"})), "angband-u-x", cs); err == nil ||
		!strings.Contains(err.Error(), "angband-user") || !strings.Contains(err.Error(), `"sso"`) {
		t.Errorf("an unknown choice: %v", err)
	}
}
