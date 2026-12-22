package authz

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/dynamic"

	"github.com/cheleb/angband-synth/api/v1alpha1"
)

// Reasons of an AnthropicOrganization's Accepted condition (plans/anthropic-organizations.md, decision 5).
const (
	AnthropicOrgValid       = "Valid"
	AnthropicOrgNoCatalog   = "NoCatalog"   // no anthropic-wif secret in the catalog: no token endpoint to ask
	AnthropicOrgRefused     = "Refused"     // Anthropic refused the exchange: the IDs, or a rule that doesn't trust us
	AnthropicOrgUnreachable = "Unreachable" // Anthropic couldn't be asked, or failed; tried again later
)

// AnthropicOrgChecker writes each AnthropicOrganization's Accepted condition (decision 5): one token exchange with
// its IDs, at the catalog's token endpoint, with a fresh ServiceAccount token of angband-authz's, as minting does. The
// token is dropped. Only the elected replica runs it.
type AnthropicOrgChecker struct {
	Dyn    dynamic.Interface
	Log    *slog.Logger
	Policy func() *Policy // the catalog: its anthropic-wif secret's endpoint
	Mint   TokenMinter
	Client *http.Client
	Now    func() time.Time
}

// Check says whether Anthropic exchanges a token with these IDs, and why not.
func (c *AnthropicOrgChecker) Check(ctx context.Context, spec v1alpha1.AnthropicOrganizationSpec) (ok bool, reason, msg string) {
	end, found := c.Policy().WIFEndpoint()
	if !found {
		return false, AnthropicOrgNoCatalog, "no anthropic-wif secret in the catalog: no token endpoint to ask"
	}
	cfg := WIFConfig{FederationRuleID: spec.FederationRuleID, OrganizationID: spec.OrganizationID,
		WorkspaceID: spec.WorkspaceID, ServiceAccountID: spec.ServiceAccountID, TokenURL: end.TokenURL, Audience: end.Audience}
	if err := cfg.validate(); err != nil {
		return false, AnthropicOrgRefused, err.Error()
	}
	_, _, err := NewWIFSource("anthropicorganization", cfg, c.Mint, c.Client, c.Log, 0).exchange(ctx)
	var refused *exchangeError
	switch {
	case err == nil:
		return true, AnthropicOrgValid, fmt.Sprintf("Anthropic organization %s exchanges angband-authz's token, with the rule %s", spec.OrganizationID, spec.FederationRuleID)
	case errors.As(err, &refused) && refused.status >= 400 && refused.status < 500 && refused.status != http.StatusTooManyRequests:
		return false, AnthropicOrgRefused, fmt.Sprintf("Anthropic refused the exchange: is the rule %s of the organization %s, and does it trust this cluster? (%s)",
			spec.FederationRuleID, spec.OrganizationID, err)
	default:
		return false, AnthropicOrgUnreachable, err.Error()
	}
}

// Sync checks one object and writes its status when it changed.
func (c *AnthropicOrgChecker) Sync(ctx context.Context, u *unstructured.Unstructured) {
	var obj v1alpha1.AnthropicOrganization
	ok, reason, msg := false, "Invalid", ""
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &obj); err != nil {
		msg = err.Error()
	} else {
		ok, reason, msg = c.Check(ctx, obj.Spec)
	}
	writeAccepted(ctx, c.Dyn, v1alpha1.AnthropicOrganizationResource, "anthropicorganization", "organization", u, ok, reason, msg, c.Now, c.Log)
}
