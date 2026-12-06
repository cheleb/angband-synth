package fakeupstream

import (
	"net/http"
	"strings"
)

// MavenFiles is the fake's Maven repository (angband-cache's tests, phase 7f), served under /maven2/ on
// repo1.maven.org and repo.maven.apache.org, and under /scalasbt/ on repo.scala-sbt.org. Anything else is a 404.
var MavenFiles = map[string]string{
	"org/angband/e2e/lib/1.0/lib-1.0.jar":    "angband e2e lib 1.0 (not really a jar)\n",
	"org/angband/e2e/lib/1.0/lib-1.0.pom":    "<project><groupId>org.angband.e2e</groupId><artifactId>lib</artifactId><version>1.0</version></project>\n",
	"org/angband/e2e/lib/maven-metadata.xml": "<metadata><groupId>org.angband.e2e</groupId><artifactId>lib</artifactId><versioning><latest>1.0</latest></versioning></metadata>\n",
}

// manager is a corporate repository manager (Nexus-like): MavenFiles under /repository/maven-central/, for Basic
// credentials equal to MirrorCredential only. Its answers say what it received, so tests can see the rewrite.
func (f *Fake) manager(w http.ResponseWriter, r *http.Request) {
	u, p, ok := r.BasicAuth()
	if f.cfg.MirrorCredential == "" || !ok || u+":"+p != f.cfg.MirrorCredential {
		w.Header().Set("WWW-Authenticate", `Basic realm="angband-e2e"`)
		http.Error(w, "fake manager: credentials required", http.StatusUnauthorized)
		return
	}
	w.Header().Set("X-Fake-Manager-Path", r.URL.Path)
	maven(w, r, "/repository/maven-central/")
}

func maven(w http.ResponseWriter, r *http.Request, root string) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	body, ok := MavenFiles[strings.TrimPrefix(r.URL.Path, root)]
	if !ok || !strings.HasPrefix(r.URL.Path, root) {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write([]byte(body))
}
