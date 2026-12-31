package agent

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// The images agents may run (plans/agent-image-list.md): AgentImage objects, each inspected by angband-users. Here is
// what the CLI, angband-api and angband-users share: an image's full name, its object's, and what an inspection says.

// The AgentImage CRD's pattern, but for the tag or digest that FullImage adds. Kept the same by a test.
var (
	imageRepoRE   = regexp.MustCompile(`^(localhost(:[0-9]{1,5})?|[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+(:[0-9]{1,5})?|[a-z0-9]([a-z0-9-]*[a-z0-9])?:[0-9]{1,5})(/[a-z0-9]+((\.|_|__|-+)[a-z0-9]+)*)+$`)
	imageTagRE    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	imageDigestRE = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)
	notNameRE     = regexp.MustCompile(`[^a-z0-9]+`)
	harnessNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

// splitImage is an image's repository, tag and digest, as written.
func splitImage(image string) (repo, tag, digest string) {
	repo, digest, _ = strings.Cut(image, "@")
	if i := strings.LastIndex(repo, ":"); i > strings.LastIndex(repo, "/") {
		repo, tag = repo[:i], repo[i+1:]
	}
	return repo, tag, digest
}

// FullImage is an image by its full name, as Kubernetes reads it: angband-agent-claude:dev is
// docker.io/library/angband-agent-claude:dev, and one with neither tag nor digest is its latest.
func FullImage(image string) (string, error) {
	image = strings.TrimSpace(image)
	repo, tag, digest := splitImage(image)
	host, path, ok := strings.Cut(repo, "/")
	if !ok || !strings.ContainsAny(host, ".:") && host != "localhost" {
		host, path = "docker.io", repo
	}
	if host == "index.docker.io" {
		host = "docker.io"
	}
	if host == "docker.io" && !strings.Contains(path, "/") {
		path = "library/" + path
	}
	full := host + "/" + path
	bad := !imageRepoRE.MatchString(full) || tag != "" && !imageTagRE.MatchString(tag) || strings.Contains(image, "@") && !imageDigestRE.MatchString(digest) ||
		tag == "" && strings.HasSuffix(strings.TrimSuffix(image, "@"+digest), ":")
	if tag == "" && digest == "" {
		tag = "latest"
	}
	if tag != "" {
		full += ":" + tag
	}
	if digest != "" {
		full += "@" + digest
	}
	if bad || len(full) > 512 {
		return "", refuse(Invalid, "%q is not an image's name (such as ghcr.io/acme/angband-agent-claude:v1)", trunc(image, 100))
	}
	return full, nil
}

// ImageObjectName is the AgentImage's name for an image's full name: the end of it, for people, and a hash of all of it.
// The chart computes the same (angband.agentImageName, templates/_helpers.tpl).
func ImageObjectName(full string) string {
	name, _, _ := strings.Cut(full, "@")
	name = notNameRE.ReplaceAllString(strings.ToLower(name[strings.LastIndex(name, "/")+1:]), "-")
	if len(name) > 50 {
		name = name[:50]
	}
	sum := sha256.Sum256([]byte(full))
	return strings.Trim(name, "-") + "-" + hex.EncodeToString(sum[:])[:8]
}

// ImageAllowed says whether an image, by its full name, comes from one of these registries: an entry is a registry or a
// path in one, and allows itself and what is under it, by whole path parts. None listed allows any. The admission policy
// angband-images says the same.
func ImageAllowed(registries []string, full string) bool {
	repo, _, _ := splitImage(full)
	return len(registries) == 0 || slices.ContainsFunc(registries, func(r string) bool { return repo == r || strings.HasPrefix(repo, r+"/") })
}

// InspectImage is the command of an inspection's pod: what the image declares, in its termination message (at most 4 KiB,
// Kubernetes' limit), so that nobody needs the right to read its logs or to run a command in it.
func InspectImage() []string {
	return []string{"sh", "-c", `out=/dev/termination-log
if [ -r "$0" ]; then { read -r v || [ -n "$v" ]; } < "$0"; printf 'contract=%.20s\n' "$v" > $out; fi
` + strings.Replace(strings.ReplaceAll(listHarnesses, `"$0"`, `"$1"`), `echo "${f##*/}"`, `printf 'harness=%.64s\n' "${f##*/}" >> $out`, 1), ContractFile, HarnessDir}
}

// ImageContents is what an inspection found.
type ImageContents struct {
	Contract  int
	Harnesses []string
}

// ParseInspection reads an inspection's termination message. The image wrote it: nothing in it is trusted but its shape.
// An error says why agents can't run the image, as the end of "its image …".
func ParseInspection(message string) (ImageContents, error) {
	var out ImageContents
	version, declared := "", 1
	for line := range strings.Lines(message) {
		k, v, _ := strings.Cut(strings.TrimRight(line, "\n"), "=")
		switch {
		case k == "contract":
			version, declared = v, 0
		case k == "harness" && harnessNameRE.MatchString(v) && !slices.Contains(out.Harnesses, v) && len(out.Harnesses) < 32:
			out.Harnesses = append(out.Harnesses, v)
		}
	}
	r := contractVersion(declared, version)
	if !r.OK {
		return ImageContents{}, fmt.Errorf("%s", r.Detail)
	}
	out.Contract, _ = strconv.Atoi(strings.TrimSpace(version))
	if out.Contract < harnessContract {
		return ImageContents{Contract: out.Contract}, fmt.Errorf("follows contract version %d, which names no harness: build it on version %d (docs/guide/10-agent-images.md)", out.Contract, harnessContract)
	}
	if len(out.Harnesses) == 0 {
		return out, fmt.Errorf("has no harness: no program in %s", HarnessDir)
	}
	slices.Sort(out.Harnesses)
	return out, nil
}

// ImageRules is the cluster's rule on images (format version 7; the chart's agents.images).
type ImageRules struct {
	// Enforce: agents and runs start on listed images only, each ready and with the profile's harness.
	Enforce bool `json:"enforce"`
}

// EnforcesImages says whether agents run the listed images only.
func (c *Config) EnforcesImages() bool { return c.Images != nil && c.Images.Enforce }

// CheckImage refuses a profile whose image isn't in the list, isn't ready, or hasn't the profile's harness, where the
// cluster enforces it. A ready one is from a registry that is allowed: angband-users says so when it isn't any more.
func (c *Config) CheckImage(ctx context.Context, dyn dynamic.Interface, p Profile) error {
	if !c.EnforcesImages() {
		return nil
	}
	image, err := c.ImageOf(p)
	if err != nil {
		return err
	}
	full, err := FullImage(image)
	if err != nil {
		return err
	}
	l, err := dyn.Resource(v1alpha1.AgentImageResource).List(ctx, metav1.ListOptions{})
	if err != nil {
		return fmt.Errorf("the images agents may run (AgentImage objects): %w", err)
	}
	for i := range l.Items {
		var o v1alpha1.AgentImage
		if err := runtime.DefaultUnstructuredConverter.FromUnstructured(l.Items[i].Object, &o); err != nil {
			return fmt.Errorf("AgentImage %s: %w", l.Items[i].GetName(), err)
		}
		if o.Spec.Image == full {
			return fits(&o, cmp.Or(p.Harness, DefaultHarness))
		}
	}
	return refuse(Invalid, "image %s isn't one agents may run: an admin adds it with `angband images add %s`", full, full)
}

// fits says whether a listed image runs agents on this harness.
func fits(o *v1alpha1.AgentImage, harness string) error {
	r := meta.FindStatusCondition(o.Status.Conditions, "Ready")
	switch {
	case r == nil || r.ObservedGeneration != o.Generation || r.Status == metav1.ConditionUnknown:
		return refuse(Unavailable, "image %s is still being inspected: try again in a moment", o.Spec.Image)
	case r.Status != metav1.ConditionTrue:
		return refuse(Invalid, "image %s can't run agents: %s", o.Spec.Image, r.Message)
	case !slices.Contains(o.Status.Harnesses, harness):
		return refuse(Invalid, "image %s hasn't the harness %s: it has %s", o.Spec.Image, harness, strings.Join(o.Status.Harnesses, ", "))
	}
	return nil
}
