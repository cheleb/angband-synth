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

{{/* The hosts angband-cache serves (providers with cache: true). */}}
{{- define "angband.cacheHosts" -}}
{{- $out := list -}}
{{- range .Values.providers }}{{ if .cache }}{{ $out = append $out .host }}{{ end }}{{ end -}}
{{ toJson $out }}
{{- end }}

{{/* The hosts the gateway passes through by SNI on 8444: angband-authz's token endpoints and angband-cache's hosts. */}}
{{- define "angband.passthroughHosts" -}}
{{- $out := list -}}
{{- range .Values.providers }}{{ if or .tokenEndpoint .cache }}{{ $out = append $out .host }}{{ end }}{{ end -}}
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
