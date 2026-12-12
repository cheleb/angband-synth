package chart

import (
	"regexp"
	"testing"
)

// OrbStack pins every image of ours by digest (plans/image-digests.md). One left on its tag isn't in the digest PRs
// and the node keeps its cached copy, so the new chart runs with the old code: angband-users did, after step 5b.
func TestOrbStackPinsOurImages(t *testing.T) {
	ours := regexp.MustCompile(`^ghcr\.io/cheleb/`)
	pinned := regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
	n := 0
	for _, o := range renderRaw(t, "../../deploy/values/orbstack.yaml") {
		for _, kind := range []string{"initContainers", "containers"} {
			cs, _ := dig(o, "spec", "template", "spec", kind).([]any)
			for _, c := range cs {
				image := str(dig(c, "image"))
				if !ours.MatchString(image) {
					continue
				}
				n++
				if !pinned.MatchString(image) {
					t.Errorf("%v %v: %s isn't pinned", o["kind"], dig(o, "metadata", "name"), image)
				}
			}
		}
	}
	if n < 5 {
		t.Errorf("only %d images of ours found", n)
	}
}
