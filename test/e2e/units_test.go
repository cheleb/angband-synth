//go:build e2e

package e2e

import (
	"os/exec"
	"testing"
)

// TestUnits keeps the spike's IDs for its unit-test runs (CI's test job runs them all anyway): each ID is the
// angband-authz unit tests it named, by the same patterns.
func TestUnits(t *testing.T) {
	for _, u := range []struct{ id, what, pattern string }{
		{"T0", "angband-authz unit tests", "."},
		{"T10a", "IP reuse, stale events, policy", "TestIdentity|TestAuthorize|TestParseGrants"},
		{"T30", "federation: exchange, cache, refresh, one exchange at a time, fails closed, both sources", "TestWIF|TestBothSources"},
		{"T39", "the GitHub App: JWT, request, narrowing, cache and renewal, fails closed, key parsing", "GitHub|SourceType|ShippedGrants|WIF"},
		{"T55u", "token endpoints: https on an allowed host, or the secret is unavailable", "TokenEndpoint"},
		{"T58", "grant checks: unknown secret, scope ceiling, expiry; tokens per scope; status on change", "CheckGrant|AuthorizeGrant|ScopedTokens|StatusWriter|Shipped"},
		{"T68u", "token connections go to the egress address, TLS and Host keep the real name", "TokenClientEgress|TokenEndpoint"},
	} {
		t.Run(u.id+" "+u.what, func(t *testing.T) {
			// The CRD tests need envtest's API server (KUBEBUILDER_ASSETS): CI's test job runs them.
			cmd := exec.Command("go", "test", "-count=1", "-run", u.pattern, "-skip", "TestCRD", "./internal/authz/")
			cmd.Dir = "../.."
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%v\n%s", err, trunc(string(out), 2000))
			}
		})
	}
}
