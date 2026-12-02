// Package prereq checks what Angband needs from the cluster but doesn't install itself.
package prereq

import (
	"fmt"

	"sigs.k8s.io/yaml"
)

// IstioExpect is what Angband needs in Istio's mesh settings.
type IstioExpect struct {
	Provider string // the ext_authz provider name the AuthorizationPolicy refers to
	Service  string // angband-authz's FQDN
	Port     int
}

type meshConfig struct {
	AccessLogFile      string `json:"accessLogFile"`
	ExtensionProviders []struct {
		Name              string `json:"name"`
		EnvoyExtAuthzGrpc *struct {
			Service string `json:"service"`
			Port    int    `json:"port"`
		} `json:"envoyExtAuthzGrpc"`
	} `json:"extensionProviders"`
}

// CheckMesh returns the problems found in Istio's mesh settings (the "mesh" key of the istio ConfigMap).
// No problems means Angband's gateway policies will find their ext_authz provider.
func CheckMesh(mesh []byte, e IstioExpect) []string {
	var m meshConfig
	if err := yaml.Unmarshal(mesh, &m); err != nil {
		return []string{fmt.Sprintf("mesh settings unreadable: %v", err)}
	}
	var problems []string
	if m.AccessLogFile == "" {
		problems = append(problems, "accessLogFile is not set: the gateway won't log ext_authz decisions")
	}
	found := false
	for _, p := range m.ExtensionProviders {
		if p.Name != e.Provider {
			continue
		}
		found = true
		switch {
		case p.EnvoyExtAuthzGrpc == nil:
			problems = append(problems, fmt.Sprintf("provider %s is not envoyExtAuthzGrpc", e.Provider))
		case p.EnvoyExtAuthzGrpc.Service != e.Service:
			problems = append(problems, fmt.Sprintf("provider %s points at %s, want %s", e.Provider, p.EnvoyExtAuthzGrpc.Service, e.Service))
		case p.EnvoyExtAuthzGrpc.Port != e.Port:
			problems = append(problems, fmt.Sprintf("provider %s uses port %d, want %d", e.Provider, p.EnvoyExtAuthzGrpc.Port, e.Port))
		}
	}
	if !found {
		problems = append(problems, fmt.Sprintf("no extensionProvider %q: every request through the gateway will be denied", e.Provider))
	}
	return problems
}
