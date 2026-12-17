package agent

import (
	"context"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"
)

// The pod of an agent just deleted has the new one's name, and is still ready: it isn't the one to wait for.
func TestWaitReadyForItsOwnPod(t *testing.T) {
	old := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "agent-a", UID: "old"}}
	now := &appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Name: "agent-a", UID: "new"}}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: PodName("a"), Namespace: "ns",
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(old, appsv1.SchemeGroupVersion.WithKind("StatefulSet"))}},
		Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
	}
	c := &Client{KC: fake.NewClientset(pod), Namespace: "ns"}
	if err := c.waitReady(context.Background(), "a", old, time.Second); err != nil {
		t.Errorf("its own pod: %v", err)
	}
	if err := c.waitReady(context.Background(), "a", now, time.Second); err == nil || !strings.Contains(err.Error(), "previous agent") {
		t.Errorf("the previous agent's pod: %v", err)
	}
}
