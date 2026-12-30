{{- define "angband.labels" -}}
app.kubernetes.io/part-of: angband
app.kubernetes.io/managed-by: {{ .Release.Service }}
helm.sh/chart: {{ .Chart.Name }}-{{ .Chart.Version }}
{{- end }}

{{/* A Kubernetes name for a host: dots become dashes. */}}
{{- define "angband.hostName" -}}
{{ . | replace "." "-" }}
{{- end }}

{{- define "angband.authzImage" -}}
{{- if .Values.authz.image.digest -}}
{{ .Values.authz.image.repository }}@{{ .Values.authz.image.digest }}
{{- else -}}
{{ .Values.authz.image.repository }}:{{ .Values.authz.image.tag }}
{{- end }}
{{- end }}

{{/* A provider's cache backend: "angband-cache" (cache: true, or a map without backend), "external", or "". */}}
{{- define "angband.cacheBackend" -}}
{{- if kindIs "map" .cache -}}
{{- $b := .cache.backend | default "angband-cache" -}}
{{- if not (has $b (list "angband-cache" "external")) }}{{ fail (printf "provider %s: cache.backend %q (angband-cache or external)" .host $b) }}{{ end -}}
{{ $b }}
{{- else if .cache -}}
angband-cache
{{- end -}}
{{- end }}

{{/* The hosts angband-cache serves (providers with cache: true, or backend angband-cache). */}}
{{- define "angband.cacheHosts" -}}
{{- $out := list -}}
{{- range .Values.providers }}{{ if eq (include "angband.cacheBackend" .) "angband-cache" }}{{ $out = append $out .host }}{{ end }}{{ end -}}
{{ toJson $out }}
{{- end }}

{{/* The hosts the gateway passes through by SNI on 8444: angband-authz's token endpoints (the providers' and
     tokenHosts), angband-cache's hosts and angband-api's GitHub. */}}
{{- define "angband.passthroughHosts" -}}
{{- $out := list -}}
{{- $gh := include "angband.apiGitHubHosts" . | fromJsonArray -}}
{{- range .Values.providers }}{{ if or .tokenEndpoint (eq (include "angband.cacheBackend" .) "angband-cache") (has .host $gh) }}{{ $out = append $out .host }}{{ end }}{{ end -}}
{{- $providers := list -}}
{{- range .Values.providers }}{{ $providers = append $providers .host }}{{ end -}}
{{- range .Values.tokenHosts -}}
{{- if has . $providers }}{{ fail (printf "tokenHosts: %s is a provider: set its tokenEndpoint instead" .) }}{{ end -}}
{{- $out = append $out . -}}
{{- end -}}
{{ toJson $out }}
{{- end }}

{{/* The external repository managers, by host: {"host": {"port": "443", "caSecret": "…"}}, from providers with
     cache.backend external (plans/phase-7f-artifact-cache.md, decision 12). */}}
{{- define "angband.managers" -}}
{{- $out := dict -}}
{{- range .Values.providers }}
{{- if eq (include "angband.cacheBackend" .) "external" }}
{{- $u := urlParse (required (printf "provider %s: cache.url is required with backend external" .host) .cache.url) }}
{{- if ne $u.scheme "https" }}{{ fail (printf "provider %s: cache.url must be https" .host) }}{{ end }}
{{- if or $u.userinfo $u.query $u.fragment }}{{ fail (printf "provider %s: cache.url without credentials, query or fragment" .host) }}{{ end }}
{{- $hp := splitList ":" $u.host }}
{{- $m := dict "port" (ternary (last $hp) "443" (gt (len $hp) 1)) "caSecret" (.cache.caSecret | default "") }}
{{- $h := index $hp 0 }}
{{- if and (hasKey $out $h) (ne (toJson (get $out $h)) (toJson $m)) }}{{ fail (printf "manager %s: named with different ports or CAs" $h) }}{{ end }}
{{- $_ := set $out $h $m }}
{{- end }}
{{- end -}}
{{ toJson $out }}
{{- end }}

{{- define "angband.cacheImage" -}}
{{- if .Values.cache.image.digest -}}
{{ .Values.cache.image.repository }}@{{ .Values.cache.image.digest }}
{{- else -}}
{{ .Values.cache.image.repository }}:{{ .Values.cache.image.tag }}
{{- end }}
{{- end }}


{{/* The OTLP endpoint: telemetry.otlpEndpoint, or the older metrics.otlpEndpoint. */}}
{{- define "angband.otlpEndpoint" -}}
{{- .Values.telemetry.otlpEndpoint | default (dig "otlpEndpoint" "" (.Values.metrics | default dict)) -}}
{{- end -}}

{{/* "true" when angband-authz signs the GitHub App's JWTs with the store's Transit engine. */}}
{{/* angband-api stores the users' personal secrets in the secret store (phase 8, step 6b). */}}
{{- define "angband.apiSecrets" -}}
{{- if and .Values.api.enabled .Values.secretStore.enabled (or (include "angband.personalKeys" . | fromJsonArray) .Values.api.webLogin.callbackUrl .Values.api.organizations.enabled) }}true{{ end }}
{{- end -}}

{{- define "angband.transit" -}}
{{- if and .Values.secretStore.enabled .Values.secretStore.transit.enabled }}true{{ end }}
{{- end -}}

{{/* The users (plans/phase-7g-users.md, decisions 1-2), checked: a JSON list of {id, github, githubId, kube,
     namespace}; kube is {} for a user without one (no kubectl). githubId (phase 8, decision 8) is the GitHub account's number, what angband-api matches a login on:
     required for every user when the API is on (api.enabled), checked whenever given. */}}
{{- define "angband.users" -}}
{{- $out := list -}}
{{- $ids := dict -}}
{{- $handles := dict -}}
{{- $gids := dict -}}
{{- range $i, $u := .Values.users -}}
{{- if not (regexMatch "^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$" (toString $u.id)) -}}
{{- fail (printf "users[%d].id %q: want a lowercase UUID (uuidgen | tr A-F a-f)" $i (toString $u.id)) -}}
{{- end -}}
{{- if hasKey $ids $u.id }}{{ fail (printf "users[%d].id %s: twice" $i $u.id) }}{{ end -}}
{{- $_ := set $ids $u.id true -}}
{{- if not $u.github }}{{ fail (printf "users[%d] (%s): github, the handle a label's author is matched to, is required" $i $u.id) }}{{ end -}}
{{- $h := lower $u.github -}}
{{- if hasKey $handles $h }}{{ fail (printf "users[%d] (%s): github %s is another user's (handles are compared ignoring case)" $i $u.id $u.github) }}{{ end -}}
{{- $_ := set $handles $h true -}}
{{- $k := $u.kube | default dict -}}
{{- if or (and $k.user $k.group) (and $u.kube (not $k.user) (not $k.group)) -}}
{{- fail (printf "users[%d] (%s): kube needs exactly one of user and group (who Kubernetes authenticates), or leave it out (angband-api only)" $i $u.id) -}}
{{- end -}}
{{- $gid := "" -}}
{{- if hasKey $u "githubId" -}}
{{- $gid = toString (int64 $u.githubId) -}}
{{- if not (regexMatch "^[1-9][0-9]{0,15}$" $gid) }}{{ fail (printf "users[%d] (%s): githubId %q: want the account's number (gh api users/%s --jq .id)" $i $u.id $gid $u.github) }}{{ end -}}
{{- if hasKey $gids $gid }}{{ fail (printf "users[%d] (%s): githubId %s is another user's" $i $u.id $gid) }}{{ end -}}
{{- $_ := set $gids $gid true -}}
{{- else -}}
{{- fail (printf "users[%d] (%s): githubId is required: each user is a User object, matched by it (gh api users/%s --jq .id)" $i $u.id $u.github) -}}
{{- end -}}
{{- $out = append $out (dict "id" $u.id "github" $u.github "githubId" $gid "kube" $k "namespace" (printf "angband-u-%s" $u.id)) -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/* What a person running agents needs in an agents' namespace: the shared one's Role angband-agent-operator, and the
     ClusterRole angband-u-agents bound in each user's. The grants are each one's own (who writes them differs). */}}
{{- define "angband.agentOperatorRules" }}
- {apiGroups: [apps], resources: [statefulsets], verbs: [get, list, watch, create, update, patch, delete]}
- {apiGroups: [""], resources: [pods], verbs: [get, list, watch]}
- {apiGroups: [""], resources: [pods/exec], verbs: [create, get]}
- {apiGroups: [batch], resources: [jobs], verbs: [get, list, watch, create, delete]}   # runs
- {apiGroups: [""], resources: [pods/log], verbs: [get]}                              # a run's output
- {apiGroups: [""], resources: [persistentvolumeclaims], verbs: [get, list, delete]}
- {apiGroups: [""], resources: [configmaps], resourceNames: [angband-agents, angband-user], verbs: [get]}
- {apiGroups: [""], resources: [events], verbs: [list]}
{{- end }}

{{/*
The personal secrets' keys (plans/phase-7g-users.md, decision 5): each user's own values, at angband/<env>/users/<id>/<KEY>
in the store. Checked against the catalog when the chart renders it: every scope-user secret is listed, and no key
is both personal and shared. A JSON list.
*/}}
{{- define "angband.personalKeys" -}}
{{- $s := .Values.secretStore -}}
{{- $keys := $s.personalKeys | default list -}}
{{- range $keys -}}
{{- if not (regexMatch "^[A-Z][A-Z0-9_]*$" .) }}{{ fail (printf "secretStore.personalKeys: %q is not a key (upper case, digits and _)" .) }}{{ end -}}
{{- if has . ($s.keys | default list) }}{{ fail (printf "secretStore: %s is in keys and personalKeys: a value is the environment's or each user's, not both" .) }}{{ end -}}
{{- end -}}
{{- if .Values.catalog.create -}}
{{- range $n, $sec := .Values.catalog.secrets -}}
{{- if and (eq ($sec.scope | default "") "user") (not (has $n $keys)) -}}
{{- fail (printf "catalog: %s is a personal secret (scope user), but not in secretStore.personalKeys: no user's value would reach angband-authz" $n) -}}
{{- end -}}
{{- if and (has $n $keys) (ne ($sec.scope | default "") "user") -}}
{{- fail (printf "secretStore.personalKeys: %s, but the catalog's %s is not scope user: angband-authz would ignore the users' values" $n $n) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- toJson $keys -}}
{{- end }}

{{/* A user's RoleBinding subject. */}}
{{- define "angband.userSubject" -}}
{{- if .kube.user }}{kind: User, apiGroup: rbac.authorization.k8s.io, name: {{ .kube.user | quote }}}
{{- else }}{kind: Group, apiGroup: rbac.authorization.k8s.io, name: {{ .kube.group | quote }}}{{ end }}
{{- end }}

{{- define "angband.apiImage" -}}
{{- if .Values.api.image.digest -}}
{{ .Values.api.image.repository }}@{{ .Values.api.image.digest }}
{{- else -}}
{{ .Values.api.image.repository }}:{{ .Values.api.image.tag }}
{{- end }}
{{- end }}

{{- define "angband.webImage" -}}
{{- if .Values.web.image.digest -}}
{{ .Values.web.image.repository }}@{{ .Values.web.image.digest }}
{{- else -}}
{{ .Values.web.image.repository }}:{{ .Values.web.image.tag }}
{{- end }}
{{- end }}

{{/* The hosts angband-api reaches for GitHub's login (api.github.url and apiUrl): a JSON list, empty when the API is
     off. Each must be a provider: the egress gateway passes them through on 8444, as token endpoints. */}}
{{- define "angband.apiGitHubHosts" -}}
{{- $out := list -}}
{{- if .Values.api.enabled -}}
{{- $providers := list -}}
{{- range .Values.providers }}{{ $providers = append $providers .host }}{{ end -}}
{{- range list .Values.api.github.url .Values.api.github.apiUrl -}}
{{- $u := urlParse . -}}
{{- if or (ne $u.scheme "https") (contains ":" $u.host) (not $u.host) }}{{ fail (printf "api.github: %q: want https://<host>, on port 443" .) }}{{ end -}}
{{- if not (has $u.host $providers) }}{{ fail (printf "api.github: %s is not one of providers: angband-api reaches it through the egress gateway" $u.host) }}{{ end -}}
{{- $out = append $out $u.host -}}
{{- end -}}
{{- end -}}
{{- toJson ($out | uniq) -}}
{{- end }}

{{- /* The profiles a trigger may use: those of the chart's own triggers, and controller.profiles for the other Repositories. */ -}}
{{- define "angband.triggerProfiles" -}}
{{- $p := .Values.controller.profiles | default list -}}
{{- range .Values.controller.triggers }}{{ $p = append $p .profile }}{{ end }}
{{- $p | uniq | sortAlpha | toJson }}
{{- end }}

{{/* The harnesses (plans/profile-harness.md), checked as the CLI, the API and the controller check them: a mistake stops
     here, not at the first agent. */}}
{{- define "angband.harnesses" -}}
{{- $creds := .Values.agents.credentials | default dict -}}
{{- $hs := .Values.agents.harnesses | default dict -}}
{{- if not (hasKey $hs "claude") }}{{ fail "agents.harnesses: claude, the default one, is missing" }}{{ end -}}
{{- $out := dict -}}
{{- range $name, $h := $hs -}}
{{- if not (regexMatch "^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$" $name) }}{{ fail (printf "agents.harnesses: %q is not a name (lower-case letters, digits and dashes, 63 at most)" $name) }}{{ end -}}
{{- $h = $h | default dict -}}
{{- range $h.credentials }}{{ if not (hasKey $creds .) }}{{ fail (printf "agents.harnesses.%s: %s is not in agents.credentials (%s)" $name . (keys $creds | sortAlpha | join ", ")) }}{{ end }}{{ end -}}
{{- $e := dict "credentials" ($h.credentials | default list) -}}
{{- with $h.image }}{{ $_ := set $e "image" . }}{{ end -}}
{{- $_ := set $out $name $e -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/* The image of the profile $name of agents.profiles: its own, its harness's, or, for claude, agents.image. */}}
{{- define "angband.profileImage" -}}
{{- $p := index .root.Values.agents.profiles .name -}}
{{- $harness := $p.harness | default "claude" -}}
{{- $hs := include "angband.harnesses" .root | fromJson -}}
{{- if not (hasKey $hs $harness) }}{{ fail (printf "agents.profiles.%s: no harness %s in agents.harnesses (%s)" .name $harness (keys $hs | sortAlpha | join ", ")) }}{{ end -}}
{{- $image := $p.image | default (index $hs $harness).image -}}
{{- if and (not $image) (ne $harness "claude") }}{{ fail (printf "agents.profiles.%s: harness %s has no image: name one, there or in agents.harnesses" .name $harness) }}{{ end -}}
{{- $image | default .root.Values.agents.image -}}
{{- end }}

{{/*
An image by its full name, as Kubernetes reads it: internal/agent.FullImage, which test/chart compares with it.
*/}}
{{- define "angband.fullImage" -}}
{{- $digest := "" -}}
{{- $name := . -}}
{{- if contains "@" . }}{{ $name = splitList "@" . | first }}{{ $digest = splitList "@" . | rest | join "@" }}{{ end -}}
{{- $parts := splitList "/" $name -}}
{{- $host := first $parts -}}
{{- if or (eq (len $parts) 1) (not (or (contains "." $host) (contains ":" $host) (eq $host "localhost"))) }}{{ $host = "docker.io" }}{{ else }}{{ $parts = rest $parts }}{{ end -}}
{{- if eq $host "index.docker.io" }}{{ $host = "docker.io" }}{{ end -}}
{{- if and (eq $host "docker.io") (eq (len $parts) 1) }}{{ $parts = prepend $parts "library" }}{{ end -}}
{{- $full := printf "%s/%s" $host (join "/" $parts) -}}
{{- if and (not $digest) (not (contains ":" (last $parts))) }}{{ $full = printf "%s:latest" $full }}{{ end -}}
{{- if $digest }}{{ $full = printf "%s@%s" $full $digest }}{{ end -}}
{{- $full -}}
{{- end }}

{{/* An AgentImage's name, from its image's full name: internal/agent.ImageObjectName. */}}
{{- define "angband.agentImageName" -}}
{{- $last := splitList "@" . | first | splitList "/" | last | lower -}}
{{- printf "%s-%s" (regexReplaceAll "[^a-z0-9]+" $last "-" | trunc 50 | trimAll "-") (sha256sum . | trunc 8) -}}
{{- end }}

{{/* agents.images.registries, checked: a registry, or a path in one; no scheme, no tag, no / at the end. */}}
{{- define "angband.imageRegistries" -}}
{{- $out := list -}}
{{- range ((.Values.agents.images | default dict).registries | default list) -}}
{{- if not (regexMatch "^(localhost|[a-z0-9]([a-z0-9-]*[a-z0-9])?([.][a-z0-9]([a-z0-9-]*[a-z0-9])?)*)(:[0-9]{1,5})?(/[a-z0-9]+(([.]|_|__|-+)[a-z0-9]+)*)*$" .) }}{{ fail (printf "agents.images.registries: %q: want a registry, or a path in one, such as ghcr.io/acme" .) }}{{ end -}}
{{- if not (regexMatch "^(localhost$|localhost/|[^/]*[.:])" .) }}{{ fail (printf "agents.images.registries: %q names no registry: Docker Hub's are docker.io/<account>, and local images docker.io/library/<name>" .) }}{{ end -}}
{{- $out = append $out . -}}
{{- end -}}
{{- toJson $out -}}
{{- end }}

{{/* The images the configuration names, by their full names: the agents', the harnesses' and the profiles'. */}}
{{- define "angband.agentImages" -}}
{{- $all := list .Values.agents.image -}}
{{- range $_, $h := .Values.agents.harnesses }}{{ $all = append $all (($h | default dict).image | default "") }}{{ end -}}
{{- range $_, $p := .Values.agents.profiles }}{{ $all = append $all ($p.image | default "") }}{{ end -}}
{{- $registries := include "angband.imageRegistries" . | fromJsonArray -}}
{{- $out := list -}}
{{- range $all | compact -}}
{{- $full := include "angband.fullImage" . -}}
{{- $repo := splitList "@" $full | first | regexFind "^[^/]+(/[^:/]+)*" -}}
{{- $ok := not $registries -}}
{{- range $registries }}{{ if or (eq $repo .) (hasPrefix (printf "%s/" .) $repo) }}{{ $ok = true }}{{ end }}{{ end -}}
{{- if not $ok }}{{ fail (printf "the image %s, which the values name, is from none of agents.images.registries (%s)" $full (join ", " $registries)) }}{{ end -}}
{{- $out = append $out $full -}}
{{- end -}}
{{- $out | uniq | sortAlpha | toJson -}}
{{- end }}

{{/* The API server, as a NetworkPolicy's peers: cluster.apiServer.ip and ips, each an address or a range. */}}
{{- define "angband.apiServerPeers" -}}
{{- $a := .Values.cluster.apiServer -}}
{{- $peers := list -}}
{{- range concat (list $a.ip) ($a.ips | default list) | compact | uniq -}}
{{- if not (regexMatch "^([0-9]{1,3}([.][0-9]{1,3}){3}|[0-9a-fA-F:]*:[0-9a-fA-F:.]*)(/[1-9][0-9]*)?$" .) }}{{ fail (printf "cluster.apiServer: %q: want an address, or a range such as 10.0.0.0/28" .) }}{{ end -}}
{{- $cidr := . -}}
{{- if not (contains "/" .) }}{{ $cidr = printf "%s/%s" . (ternary "128" "32" (contains ":" .)) }}{{ end -}}
{{- $peers = append $peers (dict "ipBlock" (dict "cidr" $cidr)) -}}
{{- end -}}
{{- if not $peers }}{{ fail "cluster.apiServer.ip (or ips) is required: the kubernetes EndpointSlice's addresses" }}{{ end -}}
{{- toJson $peers -}}
{{- end }}
