package fakeupstream

import (
	"net/http"
	"net/http/cgi"
	"os/exec"
	"strings"
)

// branchExists says whether the bare repository at dir (with or without .git) has the branch. The name is checked first: it comes from a
// request, and goes to git only as part of a refs/heads/ name, never as an option.
func branchExists(dir, branch string) bool {
	if branch == "" || strings.HasPrefix(branch, "-") || exec.Command("git", "check-ref-format", "--branch", branch).Run() != nil {
		return false
	}
	for _, d := range []string{dir + ".git", dir} { // <repo>.git or <repo>, as git http-backend finds them
		if exec.Command("git", "--git-dir", d, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil {
			return true
		}
	}
	return false
}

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
