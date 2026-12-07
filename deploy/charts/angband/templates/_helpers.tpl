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

{{/* The hosts the gateway passes through by SNI on 8444: angband-authz's token endpoints and angband-cache's hosts. */}}
{{- define "angband.passthroughHosts" -}}
{{- $out := list -}}
{{- range .Values.providers }}{{ if or .tokenEndpoint (eq (include "angband.cacheBackend" .) "angband-cache") }}{{ $out = append $out .host }}{{ end }}{{ end -}}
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
{{- define "angband.transit" -}}
{{- if and .Values.secretStore.enabled .Values.secretStore.transit.enabled }}true{{ end }}
{{- end -}}
