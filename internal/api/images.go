package api

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
	"github.com/cheleb/angband-synth/internal/api/gen"
)

// The images agents may run (plans/agent-image-list.md, step A): read by anyone, as the profiles are; added, inspected
// again and removed by an admin, as whom the API acts: Kubernetes decides who is one. angband-users inspects them.

func imagesAs(ctx context.Context) dynamic.ResourceInterface {
	return sessionOf(ctx).agents.Dyn.Resource(v1alpha1.AgentImageResource)
}

func imageObject(u *unstructured.Unstructured) (*v1alpha1.AgentImage, error) {
	var o v1alpha1.AgentImage
	return &o, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &o)
}

// agentImageOf is an AgentImage as the API says it.
func agentImageOf(o *v1alpha1.AgentImage, profiles []string) gen.AgentImage {
	out := gen.AgentImage{Name: o.Name, Image: o.Spec.Image, Managed: o.Labels[createdByLabel] == "angband-api", Profiles: append([]string{}, profiles...)}
	switch c := meta.FindStatusCondition(o.Status.Conditions, "Ready"); {
	case c == nil || c.ObservedGeneration != o.Generation || c.Status == metav1.ConditionUnknown:
		out.State = gen.AgentImageStateInspecting
	case c.Status == metav1.ConditionTrue:
		out.State = gen.AgentImageStateReady
	default:
		out.State, out.Detail = gen.AgentImageStateRefused, ptr(c.Message)
	}
	if o.Status.Contract > 0 {
		out.Contract = ptr(o.Status.Contract)
	}
	if len(o.Status.Harnesses) > 0 {
		out.Harnesses = ptr(slices.Clone(o.Status.Harnesses))
	}
	if o.Status.Digest != "" {
		out.Digest = ptr(o.Status.Digest)
	}
	if o.Status.InspectedAt != nil {
		out.InspectedAt = ptr(o.Status.InspectedAt.Time)
	}
	return out
}

// profilesByImage are the profiles, by the full name of the image their agents run.
func (s *Server) profilesByImage(ctx context.Context) (map[string][]string, *agent.Config, error) {
	ac := sessionOf(ctx).agents
	cfg, err := agent.LoadConfig(ctx, ac.KC, ac.Dyn, ac.Namespace)
	if err != nil {
		return nil, nil, err
	}
	out := map[string][]string{}
	for _, n := range sortedKeys(cfg.Profiles) {
		image, err := cfg.ImageOf(cfg.Profiles[n])
		if err != nil {
			continue // no image: its harness is gone, or has none
		}
		if full, err := agent.FullImage(image); err == nil {
			image = full // else as it is: no image of the list's
		}
		out[image] = append(out[image], n)
	}
	return out, cfg, nil
}

// ListAgentImages is the images, and those profiles name that aren't among them.
func (s *Server) ListAgentImages(ctx context.Context, _ gen.ListAgentImagesRequestObject) (gen.ListAgentImagesResponseObject, error) {
	l, err := imagesAs(ctx).List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, s.imageFailure("list", "", err)
	}
	profiles, cfg, err := s.profilesByImage(ctx)
	if err != nil {
		return nil, err
	}
	out := gen.ListAgentImages200JSONResponse{Images: []gen.AgentImage{}, Unlisted: []gen.UnlistedImage{}, Enforced: cfg.EnforcesImages()}
	listed := map[string]bool{}
	for i := range l.Items {
		o, err := imageObject(&l.Items[i])
		if err != nil {
			return nil, err
		}
		listed[o.Spec.Image] = true
		out.Images = append(out.Images, agentImageOf(o, profiles[o.Spec.Image]))
	}
	slices.SortFunc(out.Images, func(a, b gen.AgentImage) int { return strings.Compare(a.Image+" "+a.Name, b.Image+" "+b.Name) })
	for _, image := range sortedKeys(profiles) {
		if !listed[image] {
			out.Unlisted = append(out.Unlisted, gen.UnlistedImage{Image: image, Profiles: profiles[image]})
		}
	}
	return out, nil
}

// AddAgentImage writes an AgentImage, as the admin asking.
func (s *Server) AddAgentImage(ctx context.Context, req gen.AddAgentImageRequestObject) (gen.AddAgentImageResponseObject, error) {
	if req.Body == nil {
		return nil, invalid("image: the image's name")
	}
	full, err := agent.FullImage(req.Body.Image)
	if err != nil {
		return nil, err
	}
	name, by := agent.ImageObjectName(full), sessionOf(ctx).user.ID
	u, err := imagesAs(ctx).Create(ctx, &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": v1alpha1.GroupVersion.String(), "kind": "AgentImage",
		"metadata": map[string]any{"name": name, "labels": map[string]any{createdByLabel: "angband-api"}, "annotations": map[string]any{onboardedByAnno: by}},
		"spec":     map[string]any{"image": full},
	}}, metav1.CreateOptions{})
	if err != nil {
		return nil, s.imageFailure("add", full, err)
	}
	o, err := imageObject(u)
	if err != nil {
		return nil, err
	}
	s.Log.Info("agent image: added", "image", full, "by", by)
	return gen.AddAgentImage201JSONResponse(agentImageOf(o, nil)), nil
}

// InspectAgentImage has angband-users inspect it again: its spec says when it was asked.
func (s *Server) InspectAgentImage(ctx context.Context, req gen.InspectAgentImageRequestObject) (gen.InspectAgentImageResponseObject, error) {
	// To the second, as Kubernetes keeps it: asked twice within one, it's one inspection.
	body, err := json.Marshal(map[string]any{"spec": map[string]any{"requestedAt": time.Now().UTC().Format(time.RFC3339)}})
	if err != nil {
		return nil, err
	}
	u, err := imagesAs(ctx).Patch(ctx, req.Name, types.MergePatchType, body, metav1.PatchOptions{})
	if err != nil {
		return nil, s.imageFailure("inspect", req.Name, err)
	}
	o, err := imageObject(u)
	if err != nil {
		return nil, err
	}
	profiles, _, err := s.profilesByImage(ctx)
	if err != nil {
		return nil, err
	}
	s.Log.Info("agent image: inspected again", "image", o.Spec.Image, "by", sessionOf(ctx).user.ID)
	return gen.InspectAgentImage200JSONResponse(agentImageOf(o, profiles[o.Spec.Image])), nil
}

// RemoveAgentImage deletes one added here, that no profile names.
func (s *Server) RemoveAgentImage(ctx context.Context, req gen.RemoveAgentImageRequestObject) (gen.RemoveAgentImageResponseObject, error) {
	u, err := imagesAs(ctx).Get(ctx, req.Name, metav1.GetOptions{})
	if err != nil {
		return nil, s.imageFailure("remove", req.Name, err)
	}
	o, err := imageObject(u)
	if err != nil {
		return nil, err
	}
	if o.Labels[createdByLabel] != "angband-api" {
		return nil, conflict("%s wasn't added here: it's Angband's configuration's, or an operator's", o.Spec.Image)
	}
	profiles, _, err := s.profilesByImage(ctx)
	if err != nil {
		return nil, err
	}
	if by := profiles[o.Spec.Image]; len(by) > 0 {
		return nil, conflict("%s is the image of %s: give them another first", o.Spec.Image, strings.Join(by, ", "))
	}
	err = imagesAs(ctx).Delete(ctx, req.Name, metav1.DeleteOptions{Preconditions: &metav1.Preconditions{UID: &o.UID}})
	if err != nil && !apierrors.IsNotFound(err) {
		return nil, s.imageFailure("remove", req.Name, err)
	}
	s.Log.Info("agent image: removed", "image", o.Spec.Image, "by", sessionOf(ctx).user.ID)
	return gen.RemoveAgentImage204Response{}, nil
}

// imageFailure is a call's error, in words: Kubernetes decides who's an admin, and the policy which registries are allowed.
func (s *Server) imageFailure(op, image string, err error) error {
	switch {
	case apierrors.IsForbidden(err):
		s.Log.Info("forbidden", "op", op, "image", image, "err", err)
		return forbidden("only an Angband admin adds, inspects or removes an image")
	case apierrors.IsNotFound(err):
		return &Problem{Status: http.StatusNotFound, Code: gen.NotFound, Detail: "no image " + image + " in the list"}
	case apierrors.IsAlreadyExists(err):
		return conflict("%s is there already: inspect it again if it changed", image)
	case apierrors.IsConflict(err):
		return conflict("%s changed meanwhile: look again", image)
	case apierrors.IsInvalid(err):
		msg := err.Error()
		if i := strings.LastIndex(msg, "denied request: "); i >= 0 {
			msg = msg[i+len("denied request: "):]
		}
		return invalid("%s", msg)
	}
	return err
}
