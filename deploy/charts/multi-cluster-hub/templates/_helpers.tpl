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

{{- define "hub.secretName" -}}
{{- .Values.existingSecret | default (printf "%s-secret" (include "hub.fullname" .)) -}}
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

{{- define "hub.image" -}}
{{- $repository := .Values.image.repository | default "ghcr.io/kubescape/multi-cluster-hub" -}}
{{- printf "%s:%s" $repository (.Values.image.tag | default .Chart.AppVersion) -}}
{{- end -}}

{{- define "hub.seaweedfsImage" -}}
{{- printf "%s:%s" .Values.seaweedfs.image.repository .Values.seaweedfs.image.tag -}}
{{- end -}}

{{- define "hub.objectStoreEndpoint" -}}
{{- printf "http://%s:8333" (include "hub.seaweedfsName" .) -}}
{{- end -}}

{{/* The hub's plain config file. */}}
{{- define "hub.config" -}}
{{- dict
  "listenAddress" ":8080"
  "externalAddress" (include "hub.externalAddress" .)
  "databasePath" "/data/hub.db"
  "objectStore" (dict "endpoint" (include "hub.objectStoreEndpoint" .) "region" .Values.objectStore.region "bucket" .Values.objectStore.bucket)
  "reconcileInterval" .Values.config.reconcileInterval
  "metricsWithoutToken" .Values.config.metricsWithoutToken
  "logLevel" .Values.config.logLevel
  "loggerName" .Values.config.loggerName
| toPrettyJson -}}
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
      name: {{ include "hub.secretName" . }}
      key: accessKey
- name: SECRET_KEY
  valueFrom:
    secretKeyRef:
      name: {{ include "hub.secretName" . }}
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
