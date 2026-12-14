{{/*
Chart 名
*/}}
{{- define "agentre-server.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
完整名。截到 63 字符是因为 k8s 的名字字段受 DNS 规范限制。
release 名里已经含 chart 名时不再重复拼接。
*/}}
{{- define "agentre-server.fullname" -}}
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

{{- define "agentre-server.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{- define "agentre-server.labels" -}}
helm.sh/chart: {{ include "agentre-server.chart" . }}
{{ include "agentre-server.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
app.kubernetes.io/part-of: agentre
{{- end }}

{{- define "agentre-server.selectorLabels" -}}
app.kubernetes.io/name: {{ include "agentre-server.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
{{- end }}

{{/*
加密密钥 Secret 的名字：配了 encryptionKey.existingSecret 就用那个，否则用 chart 自建的。
secret.yaml 建 Secret 与 deployment.yaml 注入环境变量都走这里，两处必须一致。
*/}}
{{- define "agentre-server.encryptionKeySecretName" -}}
{{- default (include "agentre-server.fullname" .) .Values.encryptionKey.existingSecret }}
{{- end }}

{{/*
持久数据 PVC 的名字：配了 persistence.existingClaim 就用那个，否则用 chart 自建的。
*/}}
{{- define "agentre-server.dataClaimName" -}}
{{- default (printf "%s-data" (include "agentre-server.fullname" .)) .Values.persistence.existingClaim }}
{{- end }}
