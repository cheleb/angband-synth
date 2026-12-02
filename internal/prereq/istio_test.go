package prereq

import (
	"strings"
	"testing"
)

const goodMesh = `accessLogFile: /dev/stdout
extensionProviders:
- name: other
  envoyExtAuthzHttp: {service: x, port: 1}
- name: angband-authz
  envoyExtAuthzGrpc:
    service: angband-authz.egress.svc.cluster.local
    port: 9000
`

var want = IstioExpect{Provider: "angband-authz", Service: "angband-authz.egress.svc.cluster.local", Port: 9000}

func TestCheckMesh(t *testing.T) {
	if p := CheckMesh([]byte(goodMesh), want); len(p) != 0 {
		t.Fatalf("good mesh: %v", p)
	}
	for name, c := range map[string]struct{ mesh, problem string }{
		"no provider":   {"accessLogFile: /dev/stdout\n", "no extensionProvider"},
		"no access log": {strings.Replace(goodMesh, "accessLogFile: /dev/stdout\n", "", 1), "accessLogFile"},
		"wrong service": {strings.Replace(goodMesh, "angband-authz.egress.svc", "angband-authz.other.svc", 1), "points at"},
		"wrong port":    {strings.Replace(goodMesh, "port: 9000", "port: 9001", 1), "port 9001"},
		"http provider": {strings.Replace(goodMesh, "envoyExtAuthzGrpc", "envoyExtAuthzHttp", 1), "not envoyExtAuthzGrpc"},
		"unreadable":    {"extensionProviders: {", "unreadable"},
	} {
		if c.mesh == goodMesh {
			t.Fatalf("%s: the mutation didn't apply", name)
		}
		p := CheckMesh([]byte(c.mesh), want)
		if len(p) == 0 || !strings.Contains(strings.Join(p, "; "), c.problem) {
			t.Errorf("%s: problems %v, want one containing %q", name, p, c.problem)
		}
	}
}
