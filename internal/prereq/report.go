package prereq

import (
	"fmt"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
)

// Report collects what passed and what didn't.
type Report struct {
	OK       []string
	Problems []string
}

func (r *Report) ok(format string, a ...any) { r.OK = append(r.OK, fmt.Sprintf(format, a...)) }
func (r *Report) fail(format string, a ...any) {
	r.Problems = append(r.Problems, fmt.Sprintf(format, a...))
}

// Print writes the report as OK / FAIL lines.
func (r *Report) Print() {
	for _, s := range r.OK {
		fmt.Println("OK    " + s)
	}
	for _, s := range r.Problems {
		fmt.Println("FAIL  " + s)
	}
}

// imageTag is the tag of a Deployment's first container image.
func imageTag(d *appsv1.Deployment) string {
	return tagOf(d.Spec.Template.Spec.Containers[0].Image)
}

// containerTag is the tag of the named container's image (the first container's if none has that name): a pod
// whose sidecars come first would otherwise report a sidecar's version.
func containerTag(d *appsv1.Deployment, name string) string {
	for _, c := range d.Spec.Template.Spec.Containers {
		if c.Name == name {
			return tagOf(c.Image)
		}
	}
	return imageTag(d)
}

// tagOf is an image reference's tag.
func tagOf(img string) string {
	img = strings.SplitN(img, "@", 2)[0]
	if i := strings.LastIndex(img, ":"); i > strings.LastIndex(img, "/") {
		return img[i+1:]
	}
	return "(no tag)"
}
