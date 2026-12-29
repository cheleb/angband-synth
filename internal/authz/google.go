package authz

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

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
