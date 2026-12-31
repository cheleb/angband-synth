//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	nethttp "net/http"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// The images agents may run, for the admins, in the web UI (plans/agent-image-list.md, step C; T171).
func TestWebImages(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the images are the tests' own")
	}
	c := apiConnect(t)
	apiUser(t, c, "e2e-alice", aliceID)
	apiUser(t, c, "e2e-bob", bobID)
	alice, bob := newBrowser(t, c), newBrowser(t, c)
	alice.login(t, "e2e-alice", "")
	bob.login(t, "e2e-bob", "")
	const short, used = "angband-e2e-agent-added:e2e", "docker.io/library/angband-e2e-agent:e2e"
	full, err := agent.FullImage(short)
	if err != nil {
		t.Fatal(err)
	}
	name := agent.ImageObjectName(full)
	images := E.dyn.Resource(v1alpha1.AgentImageResource)
	forget := func() { _ = images.Delete(context.Background(), name, metav1.DeleteOptions{}) }
	forget()
	t.Cleanup(forget)

	type image struct {
		Name      string   `json:"name"`
		Image     string   `json:"image"`
		Managed   bool     `json:"managed"`
		State     string   `json:"state"`
		Harnesses []string `json:"harnesses"`
		Digest    *string  `json:"digest"`
	}
	find := func(t *testing.T, full string) *image {
		t.Helper()
		r := alice.call(t, nethttp.MethodGet, "/api/agent-images", "")
		var l struct {
			Images []image `json:"images"`
		}
		if r.code != nethttp.StatusOK || json.Unmarshal([]byte(r.body), &l) != nil {
			t.Fatalf("the images, as Alice: %s", r)
		}
		for i := range l.Images {
			if l.Images[i].Image == full {
				return &l.Images[i]
			}
		}
		return nil
	}
	ready := func(t *testing.T) {
		t.Helper()
		var got *image
		if !eventually(2*time.Minute, time.Second, func() bool { got = find(t, full); return got != nil && got.State == "ready" }) {
			t.Fatalf("never ready: %+v", got)
		}
		if strings.Join(got.Harnesses, ",") != "antigravity,claude" || !got.Managed || got.Digest == nil {
			t.Errorf("ready, with %+v", got)
		}
	}

	t.Run("T171a Alice adds one: inspected, then ready with its harnesses, which the form filters on", func(t *testing.T) {
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-images", `{"image":"`+short+`"}`); r.code != nethttp.StatusOK {
			t.Fatalf("add: %s", r)
		}
		ready(t)
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-images", `{"image":"library-evil/x:1"}`); r.code != nethttp.StatusBadRequest {
			t.Errorf("from a registry that isn't allowed: %s, want 400", r)
		}
	})

	t.Run("T171b Bob gets 403 on every one of these, and nothing changes", func(t *testing.T) {
		for _, x := range [][3]string{{nethttp.MethodGet, "", ""}, {nethttp.MethodPost, "", `{"image":"angband-e2e-jdk:e2e"}`},
			{nethttp.MethodPost, "/" + name + "/inspect", ""}, {nethttp.MethodDelete, "/" + name, ""}} {
			if r := bob.call(t, x[0], "/api/agent-images"+x[1], x[2]); r.code != nethttp.StatusForbidden {
				t.Errorf("%s %s as Bob: %s, want 403", x[0], x[1], r)
			}
		}
		if i := find(t, full); i == nil || i.State != "ready" {
			t.Errorf("after Bob: %+v", i)
		}
	})

	t.Run("T171c inspected again, then removed; the configuration's can't be", func(t *testing.T) {
		if r := alice.call(t, nethttp.MethodPost, "/api/agent-images/"+name+"/inspect", ""); r.code != nethttp.StatusOK || !strings.Contains(r.body, `"inspecting"`) {
			t.Fatalf("inspect again: %s", r)
		}
		ready(t)
		ours := find(t, used)
		if ours == nil {
			t.Fatalf("%s isn't listed", used)
		}
		if r := alice.call(t, nethttp.MethodDelete, "/api/agent-images/"+ours.Name, ""); r.code != nethttp.StatusConflict {
			t.Errorf("remove the configuration's: %s, want 409", r)
		}
		if r := alice.call(t, nethttp.MethodDelete, "/api/agent-images/"+name, ""); r.code/100 != 2 {
			t.Errorf("remove: %s", r)
		}
		if i := find(t, full); i != nil {
			t.Errorf("still listed: %+v", i)
		}
	})
}
