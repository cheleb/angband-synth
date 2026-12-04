package fakeupstream

import (
	"net/http"
	"net/http/cgi"
	"os/exec"
)

// gitHandler serves bare repositories under root with git's own smart-HTTP backend (clone, fetch and push).
// Credentials are checked before it (githubWeb); the backend itself trusts every request.
func gitHandler(root string) http.Handler {
	git, err := exec.LookPath("git")
	if err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "fake upstream: git not installed", http.StatusNotImplemented)
		})
	}
	return &cgi.Handler{
		Path: git,
		Args: []string{"http-backend"},
		Env: []string{
			"GIT_PROJECT_ROOT=" + root,
			"GIT_HTTP_EXPORT_ALL=1",
			"REMOTE_USER=fake", // http-backend only allows pushes from an authenticated user
			"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.receivepack", "GIT_CONFIG_VALUE_0=true",
		},
	}
}
