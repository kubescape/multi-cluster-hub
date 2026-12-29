{{/* The names of the release's objects. */}}
{{- define "hub.fullname" -}}
{{- if contains .Chart.Name .Release.Name -}}
{{- .Release.Name | trunc 63 | trimSuffix "-" -}}
{{- else -}}
{{- printf "%s-%s" .Release.Name .Chart.Name | trunc 63 | trimSuffix "-" -}}
{{- end -}}
{{- end -}}

{{- define "hub.seaweedfsName" -}}
{{- printf "%s-seaweedfs" (include "hub.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{/* The Secret with the hub's secret config. Without existingSecret, the secrets Job writes it. */}}
{{- define "hub.secretName" -}}
{{- .Values.existingSecret | default (printf "%s-secret" (include "hub.fullname" .)) -}}
{{- end -}}

{{/* The Secret with the generated credentials. Without existingSecret, the secrets Job creates it and uninstall keeps it. */}}
{{- define "hub.credentialsName" -}}
{{- .Values.existingSecret | default (printf "%s-credentials" (include "hub.fullname" .)) -}}
{{- end -}}

{{/* The release's own Secret with the values the secrets Job needs. */}}
{{- define "hub.valuesSecretName" -}}
{{- printf "%s-values" (include "hub.fullname" .) -}}
{{- end -}}

{{/* The credentials the secrets Job generates when missing, as key:length. */}}
{{- define "hub.generated" -}}
{{- $keys := list }}
{{- if .Values.seaweedfs.enabled }}{{ $keys = concat $keys (list "accessKey:20" "secretKey:40") }}{{ end }}
{{- if .Values.postgres.bundled.enabled }}{{ $keys = append $keys "postgresPassword:32" }}{{ end }}
{{- if eq .Values.hubToken.initial "generate" }}{{ $keys = append $keys "initialHubToken:32" }}{{ end }}
{{- join " " $keys -}}
{{- end -}}

{{/* In the hub's secret config, the place of a generated credential. The secrets Job replaces it. */}}
{{- define "hub.placeholder" -}}
{{- printf "@@generated:%s@@" . -}}
{{- end -}}

{{- define "hub.labels" -}}
helm.sh/chart: {{ printf "%s-%s" .Chart.Name .Chart.Version }}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}

{{/* The selector of one component: hub, seaweedfs or bucket. */}}
{{- define "hub.selectorLabels" -}}
app.kubernetes.io/name: {{ .root.Chart.Name }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
app.kubernetes.io/component: {{ .component }}
{{- end -}}

{{/* Every image of the chart: repository@digest when a digest is set, else repository:tag. */}}
{{- define "hub.imageRef" -}}
{{- if .digest -}}
{{- if not (regexMatch "^sha256:[0-9a-f]{64}$" .digest) -}}
{{- fail (printf "%s: the digest %q is not sha256:<64 hex>" .repository .digest) -}}
{{- end -}}
{{- printf "%s@%s" .repository .digest -}}
{{- else -}}
{{- printf "%s:%s" .repository .tag -}}
{{- end -}}
{{- end -}}

{{- define "hub.image" -}}
{{- include "hub.imageRef" (dict
  "repository" (.Values.image.repository | default "ghcr.io/kubescape/multi-cluster-hub")
  "tag" (.Values.image.tag | default .Chart.AppVersion)
  "digest" .Values.image.digest) -}}
{{- end -}}

{{- define "hub.seaweedfsImage" -}}
{{- include "hub.imageRef" .Values.seaweedfs.image -}}
{{- end -}}

{{- define "hub.curlImage" -}}
{{- include "hub.imageRef" .Values.hubToken.image -}}
{{- end -}}

{{- define "hub.objectStoreEndpoint" -}}
{{- printf "http://%s:8333" (include "hub.seaweedfsName" .) -}}
{{- end -}}

{{/* "true" when the hub's database is SQLite: neither postgres.host nor postgres.bundled.enabled is set. Empty otherwise. */}}
{{- define "hub.usesSQLite" -}}
{{- if and (not .Values.postgres.host) (not .Values.postgres.bundled.enabled) }}true{{ end -}}
{{- end -}}

{{- define "hub.postgresName" -}}
{{- printf "%s-postgres" (include "hub.fullname" .) | trunc 63 | trimSuffix "-" -}}
{{- end -}}

{{- define "hub.postgresImage" -}}
{{- include "hub.imageRef" .Values.postgres.bundled.image -}}
{{- end -}}

{{/* The settings the chart refuses, with the reason. */}}
{{- define "hub.validate" -}}
{{- if and .Values.postgres.host .Values.postgres.bundled.enabled }}
{{- fail "postgres: set host for your own server or bundled.enabled for the chart's, not both" }}
{{- end }}
{{- if lt (int .Values.replicaCount) 1 }}
{{- fail "replicaCount: at least one hub replica" }}
{{- end }}
{{- if and (ne (int .Values.replicaCount) 1) (include "hub.usesSQLite" .) }}
{{- fail "replicaCount: SQLite allows exactly one hub replica; set postgres.host or postgres.bundled.enabled for more" }}
{{- end }}
{{- if not (or (kindIs "bool" .Values.objectStore.pathStyle) (eq (toString .Values.objectStore.pathStyle) "")) }}
{{- fail "objectStore.pathStyle: true, false, or empty for the hub's choice" }}
{{- end }}
{{- end -}}

{{/* The hub's plain config file. */}}
{{- define "hub.config" -}}
{{- $store := dict "endpoint" .Values.objectStore.endpoint "region" .Values.objectStore.region "bucket" .Values.objectStore.bucket }}
{{- if .Values.seaweedfs.enabled }}
{{- $_ := set $store "endpoint" (include "hub.objectStoreEndpoint" .) }}
{{- end }}
{{- if kindIs "bool" .Values.objectStore.pathStyle }}
{{- $_ := set $store "pathStyle" .Values.objectStore.pathStyle }}
{{- end }}
{{- $config := dict
  "listenAddress" ":8080"
  "externalAddress" (include "hub.externalAddress" .)
  "databasePath" "/data/hub.db"
  "objectStore" $store
  "reconcileInterval" .Values.config.reconcileInterval
  "metricsWithoutToken" .Values.config.metricsWithoutToken
  "logLevel" .Values.config.logLevel
  "loggerName" .Values.config.loggerName
}}
{{- $catalogue := .Values.config.catalogue }}
{{- if or (not $catalogue.load) $catalogue.url }}
{{- $_ := set $config "catalogue" (dict "load" (eq (toString $catalogue.load) "true") "url" $catalogue.url) }}
{{- end }}
{{- $pg := .Values.postgres }}
{{- if $pg.bundled.enabled }}
{{- $_ := set $config "postgres" (dict "host" (include "hub.postgresName" .) "port" 5432 "database" $pg.database "user" $pg.user "sslMode" "disable") }}
{{- else if $pg.host }}
{{- $_ := set $config "postgres" (dict "host" $pg.host "port" (int $pg.port) "database" $pg.database "user" $pg.user "sslMode" $pg.sslMode) }}
{{- end }}
{{- $config | toPrettyJson -}}
{{- end -}}

{{/* The configured external address, else the one of the ingress, else empty. */}}
{{- define "hub.externalAddress" -}}
{{- if .Values.config.externalAddress -}}
{{- .Values.config.externalAddress -}}
{{- else if and .Values.ingress.enabled .Values.ingress.host -}}
{{- printf "%s://%s%s" (ternary "https" "http" (ne .Values.ingress.tls.secretName "")) .Values.ingress.host .Values.ingress.pathPrefix -}}
{{- end -}}
{{- end -}}

{{/* The object store keys as env, for the containers that sign S3 requests. */}}
{{- define "hub.objectStoreEnv" -}}
- name: ACCESS_KEY
  valueFrom:
    secretKeyRef:
      name: {{ include "hub.credentialsName" . }}
      key: accessKey
- name: SECRET_KEY
  valueFrom:
    secretKeyRef:
      name: {{ include "hub.credentialsName" . }}
      key: secretKey
- name: BUCKET_URL
  value: {{ printf "%s/%s" (include "hub.objectStoreEndpoint" .) .Values.objectStore.bucket | quote }}
- name: REGION
  value: {{ .Values.objectStore.region | quote }}
{{- end -}}

{{/* A shell function that answers the HTTP status of a signed S3 request. The keys stay out of argv. */}}
{{- define "hub.s3Status" -}}
s3() { printf 'user = "%s:%s"\n' "$ACCESS_KEY" "$SECRET_KEY" | curl -s -o /dev/null -w '%{http_code}' -K - --aws-sigv4 "aws:amz:$REGION:s3" "$@" "$BUCKET_URL"; }
{{- end -}}

{{- define "hub.restrictedContainer" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
{{- end -}}
