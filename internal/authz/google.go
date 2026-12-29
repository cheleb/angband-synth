package authz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// googleWIF is the catalog's source type for the organization's Gemini access.
const googleWIF = "google-wif"

// The organization's Gemini access (plans/antigravity-harness.md, step 18d): a Google Cloud project's workload identity
// pool trusts this cluster's angband-authz, which exchanges its ServiceAccount token for a Google access token.

// googleTokenURL is where the exchange is: Google's, in no catalog and no object, so nothing there can send
// angband-authz's identity elsewhere. angband-authz reaches it through the gateway (the chart's tokenHosts).
const googleTokenURL = "https://sts.googleapis.com/v1/token"

// Reasons of a GoogleCloudProject's Accepted condition.
const (
	GoogleProjectValid       = "Valid"
	GoogleProjectRefused     = "Refused"     // Google refused the exchange: the IDs, or a pool that doesn't trust us
	GoogleProjectUnreachable = "Unreachable" // Google couldn't be asked, or failed; tried again later
)

// GoogleConfig is a project's workload identity provider.
type GoogleConfig struct {
	ProjectNumber, Pool, Provider string
}

var (
	googleNumberRE = regexp.MustCompile(`^[0-9]{6,20}$`)
	googlePoolRE   = regexp.MustCompile(`^[a-z0-9-]{4,32}$`)
)

// validate holds the IDs to their shapes, as the CRD does: they make a resource name.
func (c GoogleConfig) validate() error {
	switch {
	case !googleNumberRE.MatchString(c.ProjectNumber):
		return errors.New("projectNumber is not a project's number")
	case !googlePoolRE.MatchString(c.Pool):
		return errors.New("pool is not a workload identity pool's ID")
	case !googlePoolRE.MatchString(c.Provider):
		return errors.New("provider is not a workload identity provider's ID")
	}
	return nil
}

// audience is the provider's resource name: the exchange's audience, and with https: in front, the one Google wants in the
// ServiceAccount token (the provider's default).
func (c GoogleConfig) audience() string {
	return "//iam.googleapis.com/projects/" + c.ProjectNumber + "/locations/global/workloadIdentityPools/" + c.Pool + "/providers/" + c.Provider
}

// exchangeGoogle trades a fresh ServiceAccount token for a Google access token (RFC 8693) at tokenURL.
func exchangeGoogle(ctx context.Context, tokenURL string, cfg GoogleConfig, mint TokenMinter, client *http.Client) (string, time.Duration, error) {
	if err := cfg.validate(); err != nil {
		return "", 0, &exchangeError{status: http.StatusBadRequest, msg: err.Error()}
	}
	jwt, err := mint(ctx, "https:"+cfg.audience())
	if err != nil {
		return "", 0, fmt.Errorf("minting service account token: %w", err)
	}
	form := url.Values{
		"grant_type":           {"urn:ietf:params:oauth:grant-type:token-exchange"},
		"audience":             {cfg.audience()},
		"scope":                {"https://www.googleapis.com/auth/cloud-platform"},
		"requested_token_type": {"urn:ietf:params:oauth:token-type:access_token"},
		"subject_token_type":   {"urn:ietf:params:oauth:token-type:jwt"},
		"subject_token":        {jwt},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return "", 0, err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return "", 0, fmt.Errorf("token exchange: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		// An error's body has a type and a message, never a token.
		return "", 0, &exchangeError{status: resp.StatusCode, msg: fmt.Sprintf("token exchange: HTTP %d: %.300s", resp.StatusCode, raw)}
	}
	var tr tokenResponse
	if err := json.Unmarshal(raw, &tr); err != nil || tr.AccessToken == "" || tr.ExpiresIn <= 0 || !strings.EqualFold(tr.TokenType, "bearer") {
		return "", 0, errors.New("token exchange: malformed response")
	}
	return tr.AccessToken, time.Duration(tr.ExpiresIn) * time.Second, nil
}

// GoogleProjectChecker writes each GoogleCloudProject's Accepted condition: one token exchange with its IDs, as minting
// does. The token is dropped. Only the elected replica runs it.
type GoogleProjectChecker struct {
	Dyn      dynamic.Interface
	Log      *slog.Logger
	Mint     TokenMinter
	Client   *http.Client
	Now      func() time.Time
	tokenURL string // tests only; "": Google's
}

// Check says whether Google exchanges a token with these IDs, and why not.
func (c *GoogleProjectChecker) Check(ctx context.Context, spec v1alpha1.GoogleCloudProjectSpec) (ok bool, reason, msg string) {
	at := c.tokenURL
	if at == "" {
		at = googleTokenURL
	}
	_, _, err := exchangeGoogle(ctx, at, GoogleConfig{ProjectNumber: spec.ProjectNumber, Pool: spec.Pool, Provider: spec.Provider}, c.Mint, c.Client)
	var refused *exchangeError
	switch {
	case err == nil:
		return true, GoogleProjectValid, fmt.Sprintf("Google exchanges angband-authz's token at the pool %s of %s (what it may do there is the project's IAM's to say)", spec.Pool, spec.ProjectID)
	case errors.As(err, &refused) && refused.status >= 400 && refused.status < 500 && refused.status != http.StatusTooManyRequests:
		return false, GoogleProjectRefused, fmt.Sprintf("Google refused the exchange: does the provider %s of the pool %s, in the project number %s, trust this cluster? (%s)",
			spec.Provider, spec.Pool, spec.ProjectNumber, err)
	default:
		return false, GoogleProjectUnreachable, err.Error()
	}
}

// Sync checks one object and writes its status when it changed.
func (c *GoogleProjectChecker) Sync(ctx context.Context, u *unstructured.Unstructured) {
	var obj v1alpha1.GoogleCloudProject
	ok, reason, msg := false, "Invalid", ""
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &obj); err != nil {
		msg = err.Error()
	} else {
		ok, reason, msg = c.Check(ctx, obj.Spec)
	}
	// Google unreachable for a while doesn't take an accepted project away: the next check asks again (as an
	// AnthropicOrganization, learning 96). A changed spec is checked anew.
	if cur := acceptedCondition(u); reason == GoogleProjectUnreachable && cur["status"] == "True" && cur["observedGeneration"] == u.GetGeneration() {
		c.Log.Warn("googlecloudproject check: Google unreachable, keeping it accepted", "project", u.GetName(), "err", msg)
		return
	}
	writeAccepted(ctx, c.Dyn, v1alpha1.GoogleCloudProjectResource, "googlecloudproject", "project", u, ok, reason, msg, c.Now, c.Log)
}

// GoogleSource is one project's Google access token: exchanged when it's needed, cached, renewed before it expires.
type GoogleSource struct{ tokenCache }

// NewGoogleSource exchanges at tokenURL ("": Google's; only tests have another).
func NewGoogleSource(name string, cfg GoogleConfig, mint TokenMinter, client *http.Client, log *slog.Logger, maxCache time.Duration, tokenURL string) *GoogleSource {
	if tokenURL == "" {
		tokenURL = googleTokenURL
	}
	return &GoogleSource{tokenCache{name: name, kind: googleWIF, msg: "google token minted", log: log, maxCache: maxCache, now: time.Now,
		fetch: func(ctx context.Context) (string, time.Duration, []any, error) {
			tok, ttl, err := exchangeGoogle(ctx, tokenURL, cfg, mint, client)
			return tok, ttl, []any{"pool", cfg.Pool, "provider", cfg.Provider}, err
		}}}
}

// GoogleProjectStore holds the accepted GoogleCloudProjects (Accepted=True for their current generation, as the elected
// replica wrote it): the ones a link may use.
type GoogleProjectStore struct {
	mu sync.RWMutex
	m  map[string]GoogleConfig // by name
}

func NewGoogleProjectStore() *GoogleProjectStore {
	return &GoogleProjectStore{m: map[string]GoogleConfig{}}
}

// Upsert reads an object; it says whether the accepted projects changed.
func (s *GoogleProjectStore) Upsert(u *unstructured.Unstructured) bool {
	var obj v1alpha1.GoogleCloudProject
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &obj); err != nil {
		return s.Delete(u.GetName())
	}
	accepted := false
	for _, c := range obj.Status.Conditions {
		if c.Type == "Accepted" && c.Status == metav1.ConditionTrue && c.ObservedGeneration == obj.Generation {
			accepted = true
		}
	}
	if !accepted {
		return s.Delete(u.GetName())
	}
	cfg := GoogleConfig{ProjectNumber: obj.Spec.ProjectNumber, Pool: obj.Spec.Pool, Provider: obj.Spec.Provider}
	s.mu.Lock()
	defer s.mu.Unlock()
	before, had := s.m[u.GetName()]
	s.m[u.GetName()] = cfg
	return !had || before != cfg
}

// Delete forgets an object; it says whether the accepted projects changed.
func (s *GoogleProjectStore) Delete(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, had := s.m[name]
	delete(s.m, name)
	return had
}

// Accepted are the accepted projects, by name: a copy.
func (s *GoogleProjectStore) Accepted() map[string]GoogleConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return maps.Clone(s.m)
}

// WithGoogle is the same policy with these accepted Google Cloud projects (by name): a new snapshot.
func (p *Policy) WithGoogle(projects map[string]GoogleConfig) *Policy {
	if p == nil {
		return nil
	}
	c := *p
	c.google = projects
	return &c
}

// googleOf is the Google Cloud project a repository's owner spends: its GitHubInstallation's link, to an accepted
// GoogleCloudProject. There is no fallback: why says what is missing.
func (p *Policy) googleOf(owner string) (cfg GoogleConfig, why string) {
	in, ok := p.installs[ownerKey(owner)]
	switch {
	case !ok && p.catalogOwner(owner):
		return cfg, fmt.Sprintf("%s is the catalog's own installation, which can't be linked to a Google Cloud project "+
			"(make %s a GitHubInstallation: plans/catalog-free-organizations.md)", owner, owner)
	case !ok:
		return cfg, fmt.Sprintf("Angband has no accepted installation on %s, so no Google Cloud project there", owner)
	case in.Google == "":
		return cfg, fmt.Sprintf("%s is linked to no Google Cloud project, so no Google access there, whoever holds a grant "+
			"(an operator links it: kubectl patch ghi <its installation> --type merge -p '{\"spec\":{\"google\":\"<name>\"}}')", owner)
	}
	cfg, ok = p.google[in.Google]
	if !ok {
		return cfg, fmt.Sprintf("%s is linked to the Google Cloud project %s, which isn't accepted (kubectl get gcproj %s)", owner, in.Google, in.Google)
	}
	return cfg, ""
}

const googleNoRepository = "the grant names no repository, so no organization to take a Google Cloud project from"

// googleFor is a google-wif secret as a grant for repository owner uses it: its organization's project's tokens, or
// unavailable (why).
func (p *Policy) googleFor(s *Secret, owner string) *Secret {
	c := *s
	c.Source, c.Unavailable = nil, ""
	cfg, why := GoogleConfig{}, googleNoRepository
	if owner != "" {
		cfg, why = p.googleOf(owner)
	}
	switch {
	case why != "":
		c.Unavailable = googleWIF + ": " + why
	case p.newGoogle == nil:
		c.Unavailable = googleWIF + ": not available in this process"
	default:
		c.Source = p.newGoogle(s.Name, cfg)
	}
	return &c
}

// noGoogle says why a grant's google-wif secret has no Google Cloud project for its repository's owner, or "". Such a grant
// isn't accepted: the link protects the project, whoever an admin granted the organization's access to (decision 11).
func (p *Policy) noGoogle(byName map[string]*Secret, g *AgentGrant) (reason, msg string) {
	owner, _, _ := strings.Cut(g.Repo, "/")
	for _, n := range g.Spec.Secrets {
		if byName[n].Kind != googleWIF {
			continue
		}
		if owner == "" {
			return ReasonNoRepository, fmt.Sprintf("%s: %s; start agents with the organization's access in your own namespace, on a repository", n, googleNoRepository)
		}
		if _, why := p.googleOf(owner); why != "" {
			return ReasonNoGoogleCloudProject, fmt.Sprintf("%s for %s: %s", n, g.Repo, why)
		}
	}
	return "", ""
}

// googleTokenHost is where Google's client libraries, and so agy, trade a credentials file for an access token. No agent's
// request goes there (decision 8): angband-authz answers it, with the placeholder, which it swaps on the calls that follow.
const googleTokenHost = "oauth2.googleapis.com"

func isGoogleTokenHost(host string) bool {
	return strings.EqualFold(strings.TrimSuffix(host, "."), googleTokenHost)
}

// answerGoogleToken answers POST /token for a grant that holds a google-wif secret, and refuses everything else there.
// What the request proves is not looked at: the grant is what gives access, and the answer has no secret in it.
func answerGoogleToken(headers map[string]string, secrets []*Secret, granted map[string]bool) Decision {
	path, _, _ := strings.Cut(headers[":path"], "?")
	if headers[":method"] != http.MethodPost || path != "/token" {
		return deny(DenyNotAnswered, false, "%s: only POST /token, which angband-authz answers itself", googleTokenHost)
	}
	for _, s := range secrets {
		if s.Kind == googleWIF && granted[s.Name] {
			b, _ := json.Marshal(map[string]any{"access_token": s.Placeholder, "token_type": "Bearer", "expires_in": 3599})
			return Decision{Allow: true, Answer: string(b), Used: []string{s.Name}}
		}
	}
	return deny(DenyNotAnswered, false, "%s: no Google access granted to this agent", googleTokenHost)
}
