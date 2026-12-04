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

{{- define "angband.tokenHosts" -}}
{{- $out := list -}}
{{- range .Values.providers }}{{ if .tokenEndpoint }}{{ $out = append $out .host }}{{ end }}{{ end -}}
{{ toJson $out }}
{{- end }}

{{/* The OTLP endpoint: telemetry.otlpEndpoint, or the older metrics.otlpEndpoint. */}}
{{- define "angband.otlpEndpoint" -}}
{{- .Values.telemetry.otlpEndpoint | default (dig "otlpEndpoint" "" (.Values.metrics | default dict)) -}}
{{- end -}}

{{/* "true" when angband-authz signs the GitHub App's JWTs with the store's Transit engine. */}}
{{- define "angband.transit" -}}
{{- if and .Values.secretStore.enabled .Values.secretStore.transit.enabled }}true{{ end }}
{{- end -}}
