{{/*
Expand the name of the chart.
*/}}
{{- define "inari-server.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "inari-server.fullname" -}}
{{- if .Values.fullnameOverride }}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- $name := default .Chart.Name .Values.nameOverride }}
{{- if contains $name .Release.Name }}
{{- .Release.Name | trunc 63 | trimSuffix "-" }}
{{- else }}
{{- printf "%s-%s" .Release.Name $name | trunc 63 | trimSuffix "-" }}
{{- end }}
{{- end }}
{{- end }}

{{/*
Common labels.
*/}}
{{- define "inari-server.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "inari-server.selectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels.
*/}}
{{- define "inari-server.selectorLabels" -}}
app.kubernetes.io/name: {{ include "inari-server.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: inari-server
{{- end }}

{{/*
Name of the service account to use.
*/}}
{{- define "inari-server.serviceAccountName" -}}
{{- include "inari-server.fullname" . }}
{{- end }}

{{/*
OIDC issuer URL: explicit value, or derived from the Keycloak base URL+realm.
*/}}
{{- define "inari-server.oidcIssuerUrl" -}}
{{- if .Values.oidc.issuerUrl }}
{{- .Values.oidc.issuerUrl }}
{{- else }}
{{- printf "%s/realms/%s" .Values.keycloak.baseUrl .Values.keycloak.realm }}
{{- end }}
{{- end }}

{{/*
Redis URL for the cache backend: explicit redis.url (BYO), else the bitnami
subchart's standalone master service (<fullname>-redis-master).
*/}}
{{- define "inari-server.redisUrl" -}}
{{- if .Values.redis.url }}
{{- .Values.redis.url }}
{{- else }}
{{- printf "redis://%s-redis-master:6379/0" (include "inari-server.fullname" .) }}
{{- end }}
{{- end }}

{{/*
OFREP URL for the external feature-flag provider (ADR-0016): explicit
flagsProvider.url (BYO/external), else the flipt subchart's HTTP service
(<fullname>-flipt) with Flipt's OFREP base path.
*/}}
{{- define "inari-server.flagsProviderUrl" -}}
{{- if .Values.flagsProvider.url }}
{{- .Values.flagsProvider.url }}
{{- else }}
{{- printf "http://%s-flipt:8080/ofrep" (include "inari-server.fullname" .) }}
{{- end }}
{{- end }}

{{- define "inari-server.metricsName" -}}
{{- printf "%s-metrics" (include "inari-server.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "inari-server.metricsSelectorLabels" -}}
app.kubernetes.io/name: {{ include "inari-server.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: metrics
{{- end }}

{{- define "inari-server.metricsLabels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "inari-server.metricsSelectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
kubeproxy (kubectl gateway data plane, ADR-0014 in inari-server): resource
name and selector labels. Sessions are pinned to one replica.
*/}}
{{- define "inari-server.kubeproxyName" -}}
{{- printf "%s-kubeproxy" (include "inari-server.fullname" .) | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "inari-server.kubeproxyLabels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "inari-server.kubeproxySelectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{- define "inari-server.kubeproxySelectorLabels" -}}
app.kubernetes.io/name: {{ include "inari-server.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: inari-kubeproxy
{{- end }}

{{- define "inari-server.kubeproxyMetricsName" -}}
{{- printf "%s-kubeproxy-metrics" (include "inari-server.fullname" . | trunc 45 | trimSuffix "-") | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "inari-server.kubeproxyMetricsSelectorLabels" -}}
app.kubernetes.io/name: {{ include "inari-server.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/component: kubeproxy-metrics
{{- end }}

{{- define "inari-server.kubeproxyMetricsLabels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{ include "inari-server.kubeproxyMetricsSelectorLabels" . }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/* Convert whole ms/s/m/h values for profile validation. */}}
{{- define "inari-server.durationMilliseconds" -}}
{{- $value := toString . -}}
{{- if regexMatch "^[0-9]+ms$" $value -}}
{{- int (trimSuffix "ms" $value) -}}
{{- else if regexMatch "^[0-9]+s$" $value -}}
{{- mul 1000 (int (trimSuffix "s" $value)) -}}
{{- else if regexMatch "^[0-9]+m$" $value -}}
{{- mul 60000 (int (trimSuffix "m" $value)) -}}
{{- else if regexMatch "^[0-9]+h$" $value -}}
{{- mul 3600000 (int (trimSuffix "h" $value)) -}}
{{- else -}}
{{- fail (printf "invalid whole-unit duration %q" $value) -}}
{{- end -}}
{{- end -}}
