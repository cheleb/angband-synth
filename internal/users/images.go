package users

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// ImageReconciler inspects each AgentImage (plans/agent-image-list.md, step A): a short pod on it, in a namespace of its
// own with nothing in it and no network, says which version of the agent image contract it follows and which harnesses it
// has. The pod's rights are none; what it may be is the admission policy angband-image-inspections'.
type ImageReconciler struct {
	Client client.Client
	// Namespace is the inspections' own.
	Namespace string
	// PullPolicy is the agents': an inspection sees the image an agent would get.
	PullPolicy corev1.PullPolicy
	// Registries are those images may come from; none: any.
	Registries []string
}

// The Ready condition's reasons on an AgentImage.
const (
	ReasonInspecting  = "Inspecting"
	ReasonInspected   = "Inspected"
	ReasonNotAllowed  = "RegistryNotAllowed"
	ReasonCantPull    = "CantPull"
	ReasonNotAnAgent  = "NotAnAgentImage"
	ReasonNotFinished = "NotFinished"
)

const (
	// inspectionTime holds a pull too: an agent image is 1 to 2 GB.
	inspectionTime = 10 * time.Minute
	// inspectionOf is the AgentImage's generation a pod inspects.
	inspectionOf = "angband.io/inspects-generation"
	// inspectionLabel is on every inspection's pod.
	inspectionLabel = "angband-image-inspection"
)

var imageIDRE = regexp.MustCompile(`sha256:[a-f0-9]{64}$`)

func (r *ImageReconciler) Reconcile(ctx context.Context, req reconcile.Request) (reconcile.Result, error) {
	var img v1alpha1.AgentImage
	if err := r.Client.Get(ctx, req.NamespacedName, &img); err != nil {
		return reconcile.Result{}, client.IgnoreNotFound(err) // its pod goes with it: it owns it
	}
	if !img.DeletionTimestamp.IsZero() {
		return reconcile.Result{}, nil
	}
	var pod *corev1.Pod
	var got corev1.Pod
	switch err := r.Client.Get(ctx, types.NamespacedName{Namespace: r.Namespace, Name: img.Name}, &got); {
	case err == nil:
		pod = &got
	case !apierrors.IsNotFound(err):
		return reconcile.Result{}, err
	}
	was := meta.FindStatusCondition(img.Status.Conditions, "Ready")
	if !agent.ImageAllowed(r.Registries, img.Spec.Image) {
		if was == nil || was.Reason != ReasonNotAllowed || was.ObservedGeneration != img.Generation {
			img.Status = v1alpha1.AgentImageStatus{Conditions: img.Status.Conditions}
			if err := r.say(ctx, &img, metav1.ConditionFalse, ReasonNotAllowed, "images come from "+strings.Join(r.Registries, ", ")+" only (the chart's agents.images.registries)"); err != nil {
				return reconcile.Result{}, err
			}
		}
		return reconcile.Result{}, r.remove(ctx, pod)
	}
	// Done, unless it was asked again (another generation), or its registry is allowed only since.
	if was != nil && was.ObservedGeneration == img.Generation && was.Status != metav1.ConditionUnknown && was.Reason != ReasonNotAllowed {
		return reconcile.Result{}, r.remove(ctx, pod)
	}
	if pod != nil && (!pod.DeletionTimestamp.IsZero() || pod.Annotations[inspectionOf] != strconv.FormatInt(img.Generation, 10)) {
		return reconcile.Result{}, r.remove(ctx, pod) // an earlier inspection's: its end reconciles again
	}
	if pod == nil {
		// Kept meanwhile: what the last inspection found. It isn't ready, though.
		if err := r.say(ctx, &img, metav1.ConditionUnknown, ReasonInspecting, "a pod on it is reading what it has"); err != nil {
			return reconcile.Result{}, err
		}
		if err := r.Client.Create(ctx, r.pod(&img)); err != nil && !apierrors.IsAlreadyExists(err) {
			return reconcile.Result{}, fmt.Errorf("inspecting %s: %w", img.Spec.Image, err)
		}
		return reconcile.Result{RequeueAfter: inspectionTime + time.Minute}, nil
	}
	v := inspected(pod, time.Now())
	if v == nil {
		return reconcile.Result{RequeueAfter: max(time.Until(pod.CreationTimestamp.Add(inspectionTime+time.Minute)), time.Second)}, nil
	}
	now := metav1.Now()
	img.Status = v1alpha1.AgentImageStatus{Conditions: img.Status.Conditions, Contract: v.found.Contract, Harnesses: v.found.Harnesses, Digest: v.digest, InspectedAt: &now}
	st := metav1.ConditionFalse
	if v.reason == ReasonInspected {
		st = metav1.ConditionTrue
	}
	if err := r.say(ctx, &img, st, v.reason, v.message); err != nil {
		return reconcile.Result{}, err
	}
	return reconcile.Result{}, r.remove(ctx, pod)
}

type inspection struct {
	reason, message string
	found           agent.ImageContents
	digest          string
}

// inspected says what a pod's inspection found, or nil while it goes on.
func inspected(pod *corev1.Pod, now time.Time) *inspection {
	if len(pod.Status.ContainerStatuses) > 0 {
		c := pod.Status.ContainerStatuses[0]
		if t := c.State.Terminated; t != nil {
			v := &inspection{digest: imageIDRE.FindString(c.ImageID)}
			if t.Reason == "StartError" || t.Reason == "ContainerCannotRun" {
				v.reason, v.message = ReasonNotAnAgent, "its image has no sh that runs, which the agent image contract asks for"
				return v
			}
			if pod.Status.Reason != "DeadlineExceeded" {
				var err error
				v.found, err = agent.ParseInspection(t.Message)
				if err != nil {
					v.reason, v.message = ReasonNotAnAgent, "its image "+err.Error()
				} else {
					v.reason, v.message = ReasonInspected, "it has "+strings.Join(v.found.Harnesses, ", ")
				}
				return v
			}
		}
		if w := c.State.Waiting; w != nil {
			switch w.Reason {
			case "ImagePullBackOff", "ErrImageNeverPull", "InvalidImageName": // ErrImagePull is tried again first
				return &inspection{reason: ReasonCantPull, message: trunc(cmp.Or(w.Message, w.Reason), 500)}
			}
		}
	}
	if pod.Status.Phase == corev1.PodFailed || now.Sub(pod.CreationTimestamp.Time) > inspectionTime+30*time.Second {
		return &inspection{reason: ReasonNotFinished, message: trunc(strings.TrimSuffix("its inspection didn't finish: "+cmp.Or(pod.Status.Message, pod.Status.Reason, notScheduled(pod)), ": "), 500)}
	}
	return nil
}

func notScheduled(pod *corev1.Pod) string {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse {
			return c.Message
		}
	}
	return ""
}

func trunc(s string, n int) string {
	if len(s) > n {
		return strings.ToValidUTF8(s[:n], "") + "…"
	}
	return s
}

// say writes the status, with its Ready condition.
func (r *ImageReconciler) say(ctx context.Context, img *v1alpha1.AgentImage, st metav1.ConditionStatus, reason, msg string) error {
	meta.SetStatusCondition(&img.Status.Conditions, metav1.Condition{Type: "Ready", Status: st, Reason: reason, Message: msg, ObservedGeneration: img.Generation})
	if err := r.Client.Status().Update(ctx, img); client.IgnoreNotFound(err) != nil {
		return fmt.Errorf("status of %s: %w", img.Name, err)
	}
	return nil
}

func (r *ImageReconciler) remove(ctx context.Context, pod *corev1.Pod) error {
	if pod == nil || !pod.DeletionTimestamp.IsZero() {
		return nil
	}
	return client.IgnoreNotFound(r.Client.Delete(ctx, pod, client.GracePeriodSeconds(0), client.Preconditions{UID: &pod.UID}))
}

// pod is an inspection: the image under the agents' own constraints, with nothing of Angband's in it.
func (r *ImageReconciler) pod(img *v1alpha1.AgentImage) *corev1.Pod {
	no, yes, uid := false, true, int64(10001) // the contract's user
	cmd := agent.InspectImage()
	seconds := int64(inspectionTime / time.Second)
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: r.Namespace, Name: img.Name,
			Labels:      map[string]string{"app": inspectionLabel, "app.kubernetes.io/managed-by": Manager},
			Annotations: map[string]string{inspectionOf: strconv.FormatInt(img.Generation, 10)},
			// Not blockOwnerDeletion: that would need a right on the AgentImage's finalizers.
			OwnerReferences: []metav1.OwnerReference{{APIVersion: v1alpha1.GroupVersion.String(), Kind: "AgentImage", Name: img.Name, UID: img.UID, Controller: &yes}},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			ActiveDeadlineSeconds:        &seconds,
			AutomountServiceAccountToken: &no,
			EnableServiceLinks:           &no,
			SecurityContext: &corev1.PodSecurityContext{RunAsNonRoot: &yes, RunAsUser: &uid, RunAsGroup: &uid,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault}},
			Containers: []corev1.Container{{
				Name: "inspection", Image: img.Spec.Image, ImagePullPolicy: r.PullPolicy, Command: cmd,
				TerminationMessagePolicy: corev1.TerminationMessageReadFile,
				Resources: corev1.ResourceRequirements{
					Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("16Mi")},
					Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")}},
				SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: &no, ReadOnlyRootFilesystem: &yes,
					Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
			}},
		},
	}
}

// SetupWithManager watches the AgentImages and their inspections' pods.
func (r *ImageReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).Named("angband-images").For(&v1alpha1.AgentImage{}).Owns(&corev1.Pod{}).Complete(r)
}
