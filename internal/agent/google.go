package agent

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	v1alpha1 "github.com/cheleb/angband-synth/api/v1alpha1"
)

// The organization's access to Gemini (plans/antigravity-harness.md, step 18d3): Vertex AI, on the Google Cloud project
// the repository's organization is linked to. Its calls name the project in their URLs, so the agent is told which one
// (decision 9): an ID, not a secret, and changing it gains nothing, as the token is its organization's.

// vertexHost is Vertex AI's: a choice marked byGrant that reaches it needs the organization's Google Cloud project.
const vertexHost = "aiplatform.googleapis.com"

// Google says whether the choice is the organization's access to Gemini, rather than to Claude.
func (c Credential) Google() bool { return c.ByGrant && slices.Contains(c.Hosts, vertexHost) }

// GoogleProject is what an agent is told of its organization's Google Cloud project.
type GoogleProject struct{ ID, Location string }

// links reads the GitHubInstallation and GoogleCloudProject objects.
func (c *Client) links() dynamic.Interface {
	if c.Links != nil {
		return c.Links
	}
	return c.Dyn
}

// GoogleProjectOf is the Google Cloud project the repositories of owner may use, or why there's none, as angband-authz
// decides it (NoGoogleCloudProject): the one its GitHubInstallation links, accepted for its current generation.
func (c *Client) GoogleProjectOf(ctx context.Context, owner string) (p GoogleProject, why string, err error) {
	var in v1alpha1.GitHubInstallation
	if ok, err := c.object(ctx, "GitHubInstallation", strings.ToLower(owner), &in); err != nil {
		return p, "", err
	} else if !ok {
		return p, fmt.Sprintf("Angband isn't installed on %s", owner), nil
	}
	if in.Spec.Google == "" {
		return p, fmt.Sprintf("%s is linked to no Google Cloud project", owner), nil
	}
	var g v1alpha1.GoogleCloudProject
	ok, err := c.object(ctx, "GoogleCloudProject", in.Spec.Google, &g)
	if err != nil {
		return p, "", err
	}
	if a := meta.FindStatusCondition(g.Status.Conditions, "Accepted"); !ok || a == nil || a.ObservedGeneration != g.Generation || a.Status != metav1.ConditionTrue {
		return p, fmt.Sprintf("%s is linked to the Google Cloud project %s, which isn't ready", owner, in.Spec.Google), nil
	}
	return GoogleProject{ID: g.Spec.ProjectID, Location: cmp.Or(g.Spec.Location, "global")}, "", nil
}

// object reads a cluster-scoped object into out; false: there's none.
func (c *Client) object(ctx context.Context, kind, name string, out any) (bool, error) {
	res := v1alpha1.GitHubInstallationResource
	if kind == "GoogleCloudProject" {
		res = v1alpha1.GoogleCloudProjectResource
	}
	u, err := c.links().Resource(res).Get(ctx, name, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("%s %s: %w", kind, name, err)
	}
	return true, runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, out)
}

// CheckGoogle is the project behind a choice that is the organization's access to Gemini, or a refusal that says what
// to do, before angband-authz refuses the grant.
func (c *Client) CheckGoogle(ctx context.Context, owner, prov, choice string, pr Provider) (GoogleProject, error) {
	p, why, err := c.GoogleProjectOf(ctx, owner)
	if err != nil || why == "" {
		return p, err
	}
	return p, refuse(Refused, "%s=%s is the organization's access, and %s: %sask an admin to link it (angband organizations google %s <name>)", prov, choice, why, pr.own(prov), owner)
}

// own says how to use a credential of one's own instead of the organization's; "" when the provider has none.
func (pr Provider) own(prov string) string {
	for _, n := range slices.Sorted(maps.Keys(pr.Choices)) {
		if !pr.Choices[n].ByGrant {
			return fmt.Sprintf("use your own (--credential %s=%s), or ", prov, n)
		}
	}
	return ""
}

// googleEnv is what an agent or a run is told of the organization's Google Cloud project, when one of its credentials
// needs it (chosen: provider → choice, defaults included); nil otherwise.
func (c *Client) googleEnv(ctx context.Context, creds Credentials, chosen map[string]string, owner string) (map[string]string, error) {
	for _, prov := range slices.Sorted(maps.Keys(chosen)) {
		pr := creds[prov]
		if !pr.Choices[chosen[prov]].Google() {
			continue
		}
		p, err := c.CheckGoogle(ctx, owner, prov, chosen[prov], pr)
		if err != nil {
			return nil, err
		}
		return map[string]string{"GOOGLE_CLOUD_PROJECT": p.ID, "GOOGLE_CLOUD_LOCATION": p.Location}, nil
	}
	return nil, nil
}

// NotGranted refuses the organization's access to someone no admin granted it, in words.
func (pr Provider) NotGranted(prov, choice, owner, handle string) string {
	own := pr.own(prov)
	if prov == "anthropic" {
		own = "use your own subscription (--anthropic personal, after angband secrets set CLAUDE_OAUTH), or "
	}
	return fmt.Sprintf("%s=%s is the organization's access, and an admin hasn't granted it to you on %s for your agents: "+
		"%sask an admin (angband users federated %s %s agents)", prov, choice, owner, own, handle, owner)
}
