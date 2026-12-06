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
