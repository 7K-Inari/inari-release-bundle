{{/*
Expand the name of the chart.
*/}}
{{- define "platform-config.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/*
Fully qualified app name.
*/}}
{{- define "platform-config.fullname" -}}
{{- if .Values.fullnameOverride -}}
{{- .Values.fullnameOverride | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name (include "platform-config.name" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{/*
Common labels for every first-party resource.
*/}}
{{- define "platform-config.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version | quote }}
app.kubernetes.io/name: {{ include "platform-config.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: inari-platform
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- with .Values.global.labels }}
{{ toYaml . }}
{{- end }}
{{- end -}}

{{/*
Component label helper: {{ include "platform-config.componentLabels" (dict "root" . "component" "keycloak") }}
*/}}
{{- define "platform-config.componentLabels" -}}
{{ include "platform-config.labels" .root }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/*
PostgreSQL host used by sibling components: CNPG rw service or external.
*/}}
{{- define "platform-config.postgresHost" -}}
{{- if .Values.postgresql.enabled -}}
{{- printf "%s-rw" .Values.postgresql.clusterName -}}
{{- else -}}
{{- required "externalPostgres.host is required when postgresql.enabled=false" .Values.externalPostgres.host -}}
{{- end -}}
{{- end -}}

{{- define "platform-config.postgresPort" -}}
{{- if .Values.postgresql.enabled -}}5432{{- else -}}{{ .Values.externalPostgres.port }}{{- end -}}
{{- end -}}

{{/*
Credential secret name: created by the chart from values, or an existing
secret (e.g. synced from Vault via ESO). Contract keys: inari-uri,
openfga-uri, keycloak-username, keycloak-password.
*/}}
{{- define "platform-config.dbSecretName" -}}
{{- .Values.postgresql.auth.existingSecret | default "inari-db" -}}
{{- end -}}

{{/*
Name of the kubernetes.io/basic-auth secret (username+password keys) backing
CNPG managed.roles for a given database role. With existingSecret the chart
cannot derive it, so it comes from postgresql.auth.roleSecrets.<role>
(defaults to the in-cluster convention inari-db-role-<role>).
*/}}
{{- define "platform-config.roleSecretName" -}}
{{- if .root.Values.postgresql.auth.existingSecret -}}
{{- index .root.Values.postgresql.auth.roleSecrets .role | default (printf "inari-db-role-%s" .role) -}}
{{- else -}}
{{- printf "inari-db-role-%s" .role -}}
{{- end -}}
{{- end -}}

{{/*
Keycloak base URL resolution: bundled in-cluster service when
keycloak.enabled, otherwise the external instance's (admin/backchannel) URL.
Explicit keycloak.baseUrl always wins.
*/}}
{{- define "platform-config.keycloakBaseUrl" -}}
{{- if .Values.keycloak.baseUrl -}}
{{- .Values.keycloak.baseUrl -}}
{{- else if .Values.keycloak.enabled -}}
{{- if .Values.keycloak.tlsSecret -}}
{{- "https://keycloak-service:8443" -}}
{{- else -}}
{{- "http://keycloak-service:8080" -}}
{{- end -}}
{{- else -}}
{{- required "keycloak.external.baseUrl is required when keycloak.enabled=false" .Values.keycloak.external.baseUrl -}}
{{- end -}}
{{- end -}}

{{/*
Keycloak admin client credentials secret + keys: bundled chart-created secret
or an external one synced from Vault.
*/}}
{{- define "platform-config.keycloakAdminSecretName" -}}
{{- if .Values.keycloak.adminClient.existingSecret -}}
{{- .Values.keycloak.adminClient.existingSecret -}}
{{- else if .Values.keycloak.enabled -}}
{{- "inari-keycloak-admin" -}}
{{- else -}}
{{- required "keycloak.external.adminSecret.name is required when keycloak.enabled=false" .Values.keycloak.external.adminSecret.name -}}
{{- end -}}
{{- end -}}
{{- define "platform-config.keycloakAdminClientIdKey" -}}
{{- if .Values.keycloak.adminClient.existingSecret -}}{{ .Values.keycloak.adminClient.clientIdKey }}{{- else if .Values.keycloak.enabled -}}client-id{{- else -}}{{ .Values.keycloak.external.adminSecret.clientIdKey | default "client-id" }}{{- end -}}
{{- end -}}
{{- define "platform-config.keycloakAdminClientSecretKey" -}}
{{- if .Values.keycloak.adminClient.existingSecret -}}{{ .Values.keycloak.adminClient.clientSecretKey }}{{- else if .Values.keycloak.enabled -}}client-secret{{- else -}}{{ .Values.keycloak.external.adminSecret.clientSecretKey | default "client-secret" }}{{- end -}}
{{- end -}}

{{/*
Bundled login theme resources and desired realm setting. External Keycloak
returns an empty theme so its realm remains read-only.
*/}}
{{- define "platform-config.keycloakThemeConfigMap" -}}
{{- printf "%s-login-theme" (include "platform-config.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- define "platform-config.keycloakLoginTheme" -}}
{{- if .Values.keycloak.enabled -}}
{{- if .Values.keycloak.theme.enabled -}}inari{{- else -}}keycloak.v2{{- end -}}
{{- end -}}
{{- end -}}

{{/* Render one canonical realm document; production also pins every client explicitly while development inherits the realm bound. */}}
{{- define "platform-config.realmJSON" -}}
{{- $realm := tpl (.Files.Get "files/realm-inari.json") . | fromJson -}}
{{- $_ := set $realm "accessTokenLifespan" (int .Values.keycloak.accessTokenLifespanSeconds) -}}
{{- if eq .Values.profile "production" -}}
{{- $_ := set $realm "users" (list) -}}
{{- end -}}
{{- $overrides := .Values.keycloak.clientAccessTokenLifespanSeconds | default dict -}}
{{- range $client := ($realm.clients | default list) -}}
  {{- if eq $.Values.profile "production" -}}
    {{- $seconds := int $realm.accessTokenLifespan -}}
    {{- if hasKey $overrides $client.clientId -}}
      {{- $seconds = int (get $overrides $client.clientId) -}}
    {{- end -}}
    {{- $attributes := $client.attributes | default dict -}}
    {{- $_ := set $attributes "access.token.lifespan" (printf "%d" $seconds) -}}
    {{- $_ := set $client "attributes" $attributes -}}
  {{- end -}}
{{- end -}}
{{- toJson $realm -}}
{{- end -}}
