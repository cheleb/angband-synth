package authz

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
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
		if why := c.Policy().wifUnavailable(); why != "" {
			return false, AnthropicOrgNoCatalog, "the catalog's anthropic-wif secret has no token endpoint to ask: " + why
		}
		return false, AnthropicOrgNoCatalog, "no anthropic-wif secret in the catalog: no token endpoint to ask"
	}
	// The catalog's endpoint and audience are the defaults; the object's own win (step 17, decision 2).
	cfg := WIFConfig{FederationRuleID: spec.FederationRuleID, OrganizationID: spec.OrganizationID,
		WorkspaceID: spec.WorkspaceID, ServiceAccountID: spec.ServiceAccountID,
		TokenURL: cmp.Or(spec.TokenURL, end.TokenURL), Audience: cmp.Or(spec.Audience, end.Audience)}
	if err := cfg.validate(); err != nil {
		return false, AnthropicOrgRefused, err.Error()
	}
	if err := checkTokenEndpoint(spec.TokenURL, c.Policy().tokenHosts); err != nil {
		return false, AnthropicOrgRefused, "tokenUrl: " + err.Error()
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
	// Anthropic unreachable for a while doesn't take an accepted organization away from the grants linked to it
	// (16b): it stays as it was, and the next check (10 minutes) asks again. A changed spec is checked anew.
	if cur := acceptedCondition(u); reason == AnthropicOrgUnreachable && cur["status"] == "True" && cur["observedGeneration"] == u.GetGeneration() {
		c.Log.Warn("anthropicorganization check: Anthropic unreachable, keeping it accepted", "organization", u.GetName(), "err", msg)
		return
	}
	writeAccepted(ctx, c.Dyn, v1alpha1.AnthropicOrganizationResource, "anthropicorganization", "organization", u, ok, reason, msg, c.Now, c.Log)
}

// AnthropicOrgStore holds the AnthropicOrganizations as the informer has them, and which are accepted (Accepted=True
// for their current generation, as the elected replica wrote it): the ones a link may use (decision 4).
type AnthropicOrgStore struct {
	mu sync.RWMutex
	m  map[string]WIFConfig // accepted ones, IDs only, by name
}

func NewAnthropicOrgStore() *AnthropicOrgStore { return &AnthropicOrgStore{m: map[string]WIFConfig{}} }

// Upsert reads an object; it says whether the accepted organizations changed.
func (s *AnthropicOrgStore) Upsert(u *unstructured.Unstructured) bool {
	var obj v1alpha1.AnthropicOrganization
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
	cfg := WIFConfig{FederationRuleID: obj.Spec.FederationRuleID, OrganizationID: obj.Spec.OrganizationID,
		WorkspaceID: obj.Spec.WorkspaceID, ServiceAccountID: obj.Spec.ServiceAccountID,
		Audience: obj.Spec.Audience, TokenURL: obj.Spec.TokenURL}
	s.mu.Lock()
	defer s.mu.Unlock()
	before, had := s.m[u.GetName()]
	s.m[u.GetName()] = cfg
	return !had || before != cfg
}

// Delete forgets an object; it says whether the accepted organizations changed.
func (s *AnthropicOrgStore) Delete(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, had := s.m[name]
	delete(s.m, name)
	return had
}

// Accepted are the accepted organizations' IDs, by name: a copy.
func (s *AnthropicOrgStore) Accepted() map[string]WIFConfig {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return maps.Clone(s.m)
}
