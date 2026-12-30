//go:build e2e

package e2e

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/cheleb/angband-synth/api/v1alpha1"
	"github.com/cheleb/angband-synth/internal/agent"
)

// Step 18d1 (plans/antigravity-harness.md): Google Cloud projects, checked by angband-authz with one token exchange each,
// through the gateway, against the fake's provider (FAKE_GOOGLE_PROVIDERS) and one it doesn't know (T162).
func TestGoogleCloudProjects(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the provider is the fake's")
	}
	projects := E.dyn.Resource(v1alpha1.GoogleCloudProjectResource)
	const known, unknown = "t162-known", "t162-unknown"
	forget := func() {
		for _, n := range []string{known, unknown} {
			_ = projects.Delete(bg(t), n, metav1.DeleteOptions{})
		}
	}
	forget()
	t.Cleanup(forget)
	create := func(t *testing.T, name, provider string) {
		t.Helper()
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject",
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"projectId": "e2e-gemini", "projectNumber": "100000000001", "pool": "angband", "provider": provider}}}
		if _, err := projects.Create(bg(t), u, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	accepted := func(t *testing.T, name string) (state, message string) {
		t.Helper()
		u, err := projects.Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			return "", err.Error()
		}
		conds, _, _ := unstructured.NestedSlice(u.Object, "status", "conditions")
		for _, c := range conds {
			if m, ok := c.(map[string]any); ok && m["type"] == "Accepted" && m["observedGeneration"] == u.GetGeneration() {
				return fmt.Sprintf("%v/%v", m["status"], m["reason"]), fmt.Sprint(m["message"])
			}
		}
		return "", ""
	}

	t.Run("T162a a project whose pool trusts the cluster: Valid; one Google doesn't know: Refused, saying why", func(t *testing.T) {
		create(t, known, "e2e-cluster")
		create(t, unknown, "nobody")
		var got, why string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, why = accepted(t, known); return got != "" }) || got != "True/Valid" {
			t.Errorf("%s: %q (%s), want True/Valid", known, got, why)
		}
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, why = accepted(t, unknown); return got != "" }) ||
			got != "False/Refused" || !strings.Contains(why, "invalid_target") {
			t.Errorf("%s: %q (%s), want False/Refused with Google's answer", unknown, got, why)
		}
	})

	t.Run("T162b changed to the provider that trusts us, it's checked again: Valid", func(t *testing.T) {
		if _, err := projects.Patch(bg(t), unknown, types.MergePatchType, []byte(`{"spec":{"provider":"e2e-cluster"}}`), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		var got string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got, _ = accepted(t, unknown); return got == "True/Valid" }) {
			t.Errorf("%s after the change: %q, want True/Valid", unknown, got)
		}
	})

	t.Run("T162c the API's admins can't create an organization already linked to one; an operator links any", func(t *testing.T) {
		const owner = "t162-link"
		E.deleteInstallation(t, owner)
		t.Cleanup(func() { E.deleteInstallation(t, owner) })
		cfg := rest.CopyConfig(E.cfg)
		cfg.Impersonate = rest.ImpersonationConfig{UserName: "angband:user:" + aliceID, Groups: []string{"system:authenticated"}}
		d, err := dynamic.NewForConfig(cfg)
		if err != nil {
			t.Fatal(err)
		}
		inst := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GitHubInstallation",
			"metadata": map[string]any{"name": owner, "labels": map[string]any{"angband.io/created-by": "angband-api"}},
			"spec": map[string]any{"owner": owner, "clientId": "Iv23.t162", "google": known,
				"signer": map[string]any{"transit": map[string]any{"key": "github-app-e2e_" + owner}}}}}
		if _, err = d.Resource(installationGVR).Create(bg(t), inst, metav1.CreateOptions{}); !apierrors.IsInvalid(err) || !strings.Contains(err.Error(), "nor Google Cloud project") {
			t.Fatalf("Alice creates one linked: %v, want refused by the policy", err)
		}
		unstructured.RemoveNestedField(inst.Object, "spec", "google")
		if _, err := d.Resource(installationGVR).Create(bg(t), inst, metav1.CreateOptions{}); err != nil {
			t.Fatalf("Alice creates one unlinked: %v", err)
		}
		link := []byte(`{"spec":{"google":"` + known + `"}}`)
		if _, err := E.dyn.Resource(installationGVR).Patch(bg(t), owner, types.MergePatchType, link, metav1.PatchOptions{}); err != nil {
			t.Errorf("an operator links it: %v", err)
		}
	})
}

// Step 18d2 (plans/antigravity-harness.md, decisions 8 and 11): an agent's Google tokens are its repository's organization's
// project's, none when unlinked, whoever holds a grant; and agy's own token request is answered by angband-authz, with the
// placeholder (T163). Step 18d3: the choice gemini=federated gives all of that to an agent and a run, with their project's ID,
// and refuses in words who isn't granted it, or an organization with no project (T164).
func TestGoogleCloudProjectOfRepository(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: the projects are the fake's")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	aliceNS := agent.UserNamespace(aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	projects := E.dyn.Resource(v1alpha1.GoogleCloudProjectResource)
	first, _, _ := strings.Cut(E.repo, "/")
	first = strings.ToLower(first)
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")
	for name, number := range map[string]string{"t163-first": "100000000001", "t163-second": "100000000002"} {
		id := map[string]string{"t163-first": "e2e-gemini", "t163-second": "e2e-gemini-2"}[name]
		_ = projects.Delete(bg(t), name, metav1.DeleteOptions{})
		t.Cleanup(func() { _ = projects.Delete(context.Background(), name, metav1.DeleteOptions{}) })
		u := &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject",
			"metadata": map[string]any{"name": name},
			"spec":     map[string]any{"projectId": id, "projectNumber": number, "pool": "angband", "provider": "e2e-cluster"}}}
		if _, err := projects.Create(bg(t), u, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	link := func(ctx context.Context, owner, to string) error {
		v := "null"
		if to != "" {
			v = `"` + to + `"`
		}
		_, err := E.dyn.Resource(installationGVR).Patch(ctx, owner, types.MergePatchType, []byte(`{"spec":{"google":`+v+`}}`), metav1.PatchOptions{})
		return err
	}
	t.Cleanup(func() { // a link's change is a new check of the installation: the next test needs it accepted
		_ = link(context.Background(), first, "")
		eventually(30*time.Second, 500*time.Millisecond, func() bool { return E.installationAccepted(t, first) == "True/Valid" })
	})
	if err := errors.Join(link(bg(t), first, "t163-first"), link(bg(t), "org-b", "t163-second")); err != nil {
		t.Fatal(err)
	}
	for _, o := range []string{first, "org-b"} {
		var got string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got = E.installationAccepted(t, o); return got == "True/Valid" }) {
			t.Fatalf("%s's installation, linked: %q", o, got)
		}
	}
	t.Cleanup(func() { restoreFederated(t) })
	if _, err := E.dyn.Resource(userGVR).Patch(bg(t), aliceID, types.MergePatchType,
		fmt.Appendf(nil, `{"spec":{"federated":{%q:{"agents":true,"runs":true},"org-b":{"agents":true}}}}`, first), metav1.PatchOptions{}); err != nil {
		t.Fatal(err)
	}
	grants := E.dyn.Resource(v1alpha1.AgentGrantResource).Namespace(aliceNS)
	const ph = "ANGBAND_PH_GOOGLE_FEDERATED"
	agents := map[string]struct{ repo, project, other string }{
		"t163a": {E.repo, "e2e-gemini", "e2e-gemini-2"},
		"t163b": {"org-b/angband-spike", "e2e-gemini-2", "e2e-gemini"},
	}
	for name, a := range agents {
		t.Cleanup(func() { agentDown(t, aliceNS, name) })
		// Each link was a new look at its installation: for a moment, a replica of angband-authz may not have it again yet.
		var r cliResult
		if !eventually(30*time.Second, 2*time.Second, func() bool {
			r = alice.run(t, "", "up", a.repo, "--name", name, "--ttl", "10m")
			return r.code == 0 || !strings.Contains(r.String(), "GitHub couldn't be asked") && !strings.Contains(r.String(), "UnknownInstallation")
		}) || r.code != 0 {
			t.Fatalf("up %s: %s", a.repo, r)
		}
	}
	vertex := func(t *testing.T, name, project string) http {
		t.Helper()
		return E.curlIn(t, aliceNS, agent.PodName(name), fmt.Sprintf(`-m 30 -H "Authorization: Bearer %s" -H 'content-type: application/json' `+
			`-d '{"contents":[]}' https://aiplatform.googleapis.com/v1/projects/%s/locations/global/publishers/google/models/m:generateContent`, ph, project))
	}
	const told = `echo "$GOOGLE_CLOUD_PROJECT $GOOGLE_CLOUD_LOCATION key=${GEMINI_API_KEY-unset}"`
	const ask = `-m 30 -d 'grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer&assertion=x' https://oauth2.googleapis.com/token`

	t.Run("T163a without the secret: no answer to the token request, no call", func(t *testing.T) {
		for name, a := range agents {
			if h := E.curlIn(t, aliceNS, agent.PodName(name), ask); h.code != 403 || strings.Contains(h.body, ph) {
				t.Errorf("%s asks for a token: %d %s, want 403", name, h.code, h.body)
			}
			if h := vertex(t, name, a.project); h.code != 403 {
				t.Errorf("%s calls Vertex AI: %d %s, want 403", name, h.code, h.body)
			}
		}
	})

	for name := range agents {
		g, err := grants.Get(bg(t), name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		secrets, _, _ := unstructured.NestedStringSlice(g.Object, "spec", "secrets")
		hosts, _, _ := unstructured.NestedStringSlice(g.Object, "spec", "hosts")
		_ = unstructured.SetNestedStringSlice(g.Object, append(secrets, "GOOGLE_FEDERATED"), "spec", "secrets")
		_ = unstructured.SetNestedStringSlice(g.Object, append(hosts, "aiplatform.googleapis.com", "oauth2.googleapis.com"), "spec", "hosts")
		if _, err := grants.Update(bg(t), g, metav1.UpdateOptions{}); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("T163b with it: the token request gets the placeholder, and each call its organization's project's token", func(t *testing.T) {
		for name, a := range agents {
			var h http
			if !eventually(30*time.Second, time.Second, func() bool { h = E.curlIn(t, aliceNS, agent.PodName(name), ask); return h.code == 200 }) ||
				!strings.Contains(h.body, `"access_token":"`+ph+`"`) {
				t.Errorf("%s asks for a token: %d %s, want the placeholder", name, h.code, h.body)
			}
			if h := vertex(t, name, a.project); h.code != 200 || !strings.Contains(h.body, `"project":"`+a.project+`"`) {
				t.Errorf("%s calls Vertex AI: %d %s, want %s's answer", name, h.code, h.body, a.project)
			}
			if h := vertex(t, name, a.other); h.code != 403 || !strings.Contains(h.body, "PERMISSION_DENIED") {
				t.Errorf("%s names the other organization's project: %d %s, want Google's refusal", name, h.code, h.body)
			}
		}
	})

	t.Run("T163c org-b unlinked: nothing for its agent, though Alice is granted it; linked again, it works", func(t *testing.T) {
		if err := link(bg(t), "org-b", ""); err != nil {
			t.Fatal(err)
		}
		var got string
		if !eventually(30*time.Second, 500*time.Millisecond, func() bool { got = E.acceptedIn(t, aliceNS, "t163b"); return got == "False/NoGoogleCloudProject" }) {
			t.Errorf("t163b, org-b unlinked: %s, want False/NoGoogleCloudProject", got)
		}
		if h := vertex(t, "t163b", "e2e-gemini-2"); h.code != 403 || strings.Contains(h.body, "PERMISSION_DENIED") {
			t.Errorf("t163b calls Vertex AI: %d %s, want angband-authz's refusal", h.code, h.body)
		}
		if h := E.curlIn(t, aliceNS, agent.PodName("t163b"), ask); h.code != 403 {
			t.Errorf("t163b asks for a token: %d %s, want 403", h.code, h.body)
		}
		if got := E.acceptedIn(t, aliceNS, "t163a"); got != "True/Valid" {
			t.Errorf("t163a, on the first organization: %s", got)
		}
		if err := link(bg(t), "org-b", "t163-second"); err != nil {
			t.Fatal(err)
		}
		var h http
		if !eventually(30*time.Second, time.Second, func() bool { h = vertex(t, "t163b", "e2e-gemini-2"); return h.code == 200 }) {
			t.Errorf("t163b, linked again: %d %s", h.code, h.body)
		}
	})
	up := func(t *testing.T, u user, ns, name, repo string, args ...string) cliResult {
		t.Helper()
		t.Cleanup(func() { agentDown(t, ns, name) })
		var r cliResult
		eventually(30*time.Second, 2*time.Second, func() bool {
			r = u.run(t, "", append([]string{"up", repo, "--name", name, "--profile", "antigravity", "--ttl", "10m", "--credential", "gemini=federated"}, args...)...)
			return r.code == 0 || !strings.Contains(r.String(), "GitHub couldn't be asked") && !strings.Contains(r.String(), "UnknownInstallation")
		})
		return r
	}

	t.Run("T164a Alice, granted, starts one on each organization's project, and is told which", func(t *testing.T) {
		for name, a := range map[string]struct{ repo, project string }{"t164a": {E.repo, "e2e-gemini"}, "t164b": {"org-b/angband-spike", "e2e-gemini-2"}} {
			if r := up(t, alice, aliceNS, name, a.repo); r.code != 0 {
				t.Errorf("up %s: %s", a.repo, r)
				continue
			}
			if got := strings.TrimSpace(E.shIn(t, aliceNS, agent.PodName(name), told).stdout); got != a.project+" global key=unset" {
				t.Errorf("%s is told %q, want %s", name, got, a.project)
			}
			if h := E.curlIn(t, aliceNS, agent.PodName(name), ask); h.code != 200 || !strings.Contains(h.body, ph) {
				t.Errorf("%s asks for a token: %d %s", name, h.code, h.body)
			}
			if h := vertex(t, name, a.project); h.code != 200 || !strings.Contains(h.body, `"project":"`+a.project+`"`) {
				t.Errorf("%s calls Vertex AI: %d %s", name, h.code, h.body)
			}
		}
	})

	t.Run("T164c a labelled run on the organization's access is told its project", func(t *testing.T) {
		n := E.newIssue(t, "T164c")
		E.labelIssue(t, aliceWriter, n, "angband:e2e-gemini") // its command fails without the project, or with a key
		s := E.waitIssue(t, n, 3*time.Minute, "done", func(s issueState) bool {
			return slices.Contains(s.labels, "angband:done") || slices.Contains(s.labels, "angband:failed")
		})
		if !hasComment(s, "succeeded") {
			t.Errorf("comments %q", s.comments)
		}
	})

	t.Run("T164b refused, in words, and nothing started: Bob, not granted; Alice, on an organization with no project", func(t *testing.T) {
		if _, err := E.dyn.Resource(userGVR).Patch(bg(t), bobID, types.MergePatchType, []byte(`{"spec":{"federated":null}}`), metav1.PatchOptions{}); err != nil {
			t.Fatal(err)
		}
		var r cliResult
		if !eventually(15*time.Second, time.Second, func() bool { // angband-api sees the change on its watch
			r = up(t, bob, agent.UserNamespace(bobID), "t164c", E.repo)
			return r.code != 0
		}) || !strings.Contains(r.stderr, "hasn't granted it to you on ") || !strings.Contains(r.stderr, "--credential gemini=personal") {
			t.Errorf("Bob's: %s", r)
		}
		if err := link(bg(t), "org-b", ""); err != nil {
			t.Fatal(err)
		}
		if r := up(t, alice, aliceNS, "t164d", "org-b/angband-spike"); r.code == 0 || !strings.Contains(r.stderr, "org-b is linked to no Google Cloud project") {
			t.Errorf("Alice's: %s", r)
		}
		// Her agent there can't be extended either.
		if r := alice.run(t, "", "extend", "t163b", "--ttl", "10m"); r.code == 0 || !strings.Contains(r.stderr, "org-b is linked to no Google Cloud project") {
			t.Errorf("extend: %s", r)
		}
		for ns, name := range map[string]string{agent.UserNamespace(bobID): "t164c", aliceNS: "t164d"} {
			if _, err := E.kc.AppsV1().StatefulSets(ns).Get(bg(t), agent.StatefulSetName(name), metav1.GetOptions{}); !apierrors.IsNotFound(err) {
				t.Errorf("%s: an agent started anyway: %v", name, err)
			}
		}
	})
}

// Step 18e (plans/antigravity-harness.md): an admin adds a Google Cloud project through the API (the CLI) and links an
// organization to it, told first who may use it at once; Bob can't. The admission policy holds the admins to that,
// whatever their client (T165).
func TestGoogleCloudProjectsThroughTheAPI(t *testing.T) {
	if E.real {
		t.Skip("stage 1 only: it needs the fake's provider and org-b")
	}
	c := apiConnect(t)
	alice, _ := apiUser(t, c, "e2e-alice", aliceID)
	bob, _ := apiUser(t, c, "e2e-bob", bobID)
	const added, byHand = "t165-added", "t165-by-hand"
	projects := E.dyn.Resource(v1alpha1.GoogleCloudProjectResource)
	object := func(name string, labels map[string]any, spec map[string]any) *unstructured.Unstructured {
		s := map[string]any{"projectId": "e2e-gemini", "projectNumber": "100000000001", "pool": "angband", "provider": "e2e-cluster"}
		for k, v := range spec {
			s[k] = v
		}
		return &unstructured.Unstructured{Object: map[string]any{"apiVersion": "angband.io/v1alpha1", "kind": "GoogleCloudProject",
			"metadata": map[string]any{"name": name, "labels": labels}, "spec": s}}
	}
	patch := func(d dynamic.Interface, p string) error {
		_, err := d.Resource(installationGVR).Patch(context.Background(), "org-b", types.MergePatchType, []byte(p), metav1.PatchOptions{})
		return err
	}
	forget := func() {
		_ = patch(E.dyn, `{"spec":{"google":null}}`)
		for _, n := range []string{added, byHand, "t165-bob", "t165-elsewhere", "t165-unlabelled"} {
			_ = projects.Delete(context.Background(), n, metav1.DeleteOptions{})
		}
	}
	forget()
	E.installation(t, "org-b", "Iv1.e2eorgb", "4343", "github-app-e2e_org-b")
	t.Cleanup(func() {
		forget()
		eventually(30*time.Second, 500*time.Millisecond, func() bool { return E.installationAccepted(t, "org-b") == "True/Valid" })
	})
	link := func(t *testing.T) string {
		t.Helper()
		u, err := E.dyn.Resource(installationGVR).Get(bg(t), "org-b", metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		l, _, _ := unstructured.NestedString(u.Object, "spec", "google")
		return l
	}
	if _, err := projects.Create(bg(t), object(byHand, nil, nil), metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	cfg := rest.CopyConfig(E.cfg)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: "angband:user:" + aliceID, Groups: []string{"system:authenticated"}}
	asAlice, err := dynamic.NewForConfig(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ids := func(provider string) []string {
		return []string{"--project-id", "e2e-gemini", "--project-number", "100000000001", "--pool", "angband", "--provider", provider}
	}

	t.Run("T165a Alice adds a project: ready, labelled as the API's, its IDs never listed; Bob can't", func(t *testing.T) {
		if r := bob.run(t, "", append([]string{"organizations", "google", "add", "t165-bob"}, ids("e2e-cluster")...)...); r.code == 0 || !strings.Contains(r.stderr, "only an Angband admin") {
			t.Errorf("Bob adds: %s", r)
		}
		r := alice.run(t, "", append([]string{"organizations", "google", "add", added}, ids("e2e-cluster")...)...)
		if r.code != 0 || !strings.Contains(r.stdout, added+": ready") {
			t.Fatalf("added: %s", r)
		}
		u, err := projects.Get(bg(t), added, metav1.GetOptions{})
		if err != nil || u.GetLabels()["angband.io/created-by"] != "angband-api" || u.GetAnnotations()["angband.io/onboarded-by"] != aliceID {
			t.Errorf("the object: %v %v", err, u)
		}
		if r := alice.run(t, "", "organizations", "google"); r.code != 0 || !strings.Contains(r.stdout, added) || strings.Contains(r.stdout, "e2e-gemini") || strings.Contains(r.stdout, "100000000001") {
			t.Errorf("the list, names only: %s", r)
		}
	})

	t.Run("T165b she links org-b to it, and is told who may use it; linked, it can't be removed; unlinked, it can", func(t *testing.T) {
		if r := bob.run(t, "", "organizations", "google", "org-b", added, "--yes"); r.code == 0 || link(t) != "" {
			t.Errorf("Bob links: %s, linked %q", r, link(t))
		}
		r := alice.run(t, "", "organizations", "google", "org-b", added, "--yes")
		if r.code != 0 || link(t) != added || !strings.Contains(r.stderr, "org-b's access") {
			t.Fatalf("linked: %s, linked %q", r, link(t))
		}
		if r := alice.run(t, "", "organizations"); r.code != 0 || !strings.Contains(r.stdout, added+" (ready)") {
			t.Errorf("the organizations: %s", r)
		}
		if r := alice.run(t, "", "organizations", "google", "remove", added, "--yes"); r.code == 0 || !strings.Contains(r.stderr, "linked by org-b: unlink it first") {
			t.Errorf("removed while linked: %s", r)
		}
		if r := alice.run(t, "", "organizations", "google", "remove", byHand, "--yes"); r.code == 0 || !strings.Contains(r.stderr, "wasn't added here") {
			t.Errorf("one by hand removed: %s", r)
		}
		if r := alice.run(t, "", "organizations", "google", "org-b", "none"); r.code != 0 || link(t) != "" {
			t.Fatalf("unlinked: %s, linked %q", r, link(t))
		}
		if r := alice.run(t, "", "organizations", "google", "remove", added, "--yes"); r.code != 0 {
			t.Errorf("removed: %s", r)
		}
		if _, err := projects.Get(bg(t), added, metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Errorf("still there: %v", err)
		}
	})

	t.Run("T165c the policy: an admin's client changes a link alone, adds no other location, no unlabelled project, removes none by hand", func(t *testing.T) {
		if err := patch(asAlice, `{"spec":{"google":"`+byHand+`","installationId":"1"}}`); !apierrors.IsInvalid(err) {
			t.Errorf("Alice links org-b and changes its installation: %v, want refused by the policy", err)
		}
		mine := map[string]any{"angband.io/created-by": "angband-api"}
		for _, u := range []*unstructured.Unstructured{object("t165-elsewhere", mine, map[string]any{"location": "europe-west1"}), object("t165-unlabelled", nil, nil)} {
			if _, err := asAlice.Resource(v1alpha1.GoogleCloudProjectResource).Create(bg(t), u, metav1.CreateOptions{}); !apierrors.IsInvalid(err) {
				t.Errorf("Alice adds %s: %v, want refused by the policy", u.GetName(), err)
			}
		}
		if err := asAlice.Resource(v1alpha1.GoogleCloudProjectResource).Delete(bg(t), byHand, metav1.DeleteOptions{}); !apierrors.IsInvalid(err) {
			t.Errorf("Alice deletes one by hand: %v, want refused by the policy", err)
		}
	})
}
