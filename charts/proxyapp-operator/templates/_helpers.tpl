{{/*
Expand the name of the chart.
*/}}
{{- define "proxyapp-operator.name" -}}
{{- default .Chart.Name .Values.nameOverride | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Create a default fully qualified app name.
*/}}
{{- define "proxyapp-operator.fullname" -}}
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
Create chart name and version as used by the chart label.
*/}}
{{- define "proxyapp-operator.chart" -}}
{{- printf "%s-%s" .Chart.Name .Chart.Version | replace "+" "_" | trunc 63 | trimSuffix "-" }}
{{- end }}

{{/*
Common labels
*/}}
{{- define "proxyapp-operator.labels" -}}
helm.sh/chart: {{ include "proxyapp-operator.chart" . }}
{{ include "proxyapp-operator.selectorLabels" . }}
{{- if .Chart.AppVersion }}
app.kubernetes.io/version: {{ .Chart.AppVersion | quote }}
{{- end }}
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end }}

{{/*
Selector labels
*/}}
{{- define "proxyapp-operator.selectorLabels" -}}
app.kubernetes.io/name: {{ include "proxyapp-operator.name" . }}
app.kubernetes.io/instance: {{ .Release.Name }}
control-plane: controller-manager
{{- end }}

{{/*
Create the name of the service account to use
*/}}
{{- define "proxyapp-operator.serviceAccountName" -}}
{{- if .Values.serviceAccount.create }}
{{- default (include "proxyapp-operator.fullname" .) .Values.serviceAccount.name }}
{{- else }}
{{- default "default" .Values.serviceAccount.name }}
{{- end }}
{{- end }}

{{/*
Validate one tier in .Values.config.types.<name>
*/}}
{{- define "proxyapp-operator.validateTier" -}}
{{- $name := .name -}}
{{- $tier := .tier -}}
{{- $enabled := true -}}
{{- if hasKey $tier "enabled" -}}
{{- $enabled = $tier.enabled -}}
{{- end -}}
{{- if $enabled -}}
  {{- if empty (trim (default "" $tier.entryPoint)) -}}
    {{- fail (printf "config.types.%s.entryPoint must not be empty when config.types.%s.enabled is true" $name $name) -}}
  {{- end -}}
  {{- if empty (trim (default "" $tier.domainSuffix)) -}}
    {{- fail (printf "config.types.%s.domainSuffix is required when config.types.%s.enabled is true (set a domain suffix or set config.types.%s.enabled=false)" $name $name $name) -}}
  {{- end -}}
  {{- $tls := default dict $tier.tls -}}
  {{- $mode := trim (default "none" $tls.mode) -}}
  {{- if eq $mode "none" -}}
    {{- if or (not (empty $tls.certResolver)) (not (empty $tls.secretName)) (not (empty $tls.domains)) -}}
      {{- fail (printf "config.types.%s.tls.mode is \"none\", so certResolver, domains, and secretName must be empty" $name) -}}
    {{- end -}}
  {{- else if eq $mode "certResolver" -}}
    {{- if empty (trim (default "" $tls.certResolver)) -}}
      {{- fail (printf "config.types.%s.tls.certResolver is required when tls.mode is \"certResolver\"" $name) -}}
    {{- end -}}
    {{- if not (empty $tls.secretName) -}}
      {{- fail (printf "config.types.%s.tls.secretName cannot be set when tls.mode is \"certResolver\"" $name) -}}
    {{- end -}}
  {{- else if eq $mode "secretName" -}}
    {{- if empty (trim (default "" $tls.secretName)) -}}
      {{- fail (printf "config.types.%s.tls.secretName is required when tls.mode is \"secretName\"" $name) -}}
    {{- end -}}
    {{- if or (not (empty $tls.certResolver)) (not (empty $tls.domains)) -}}
      {{- fail (printf "config.types.%s.tls.certResolver and domains cannot be set when tls.mode is \"secretName\"" $name) -}}
    {{- end -}}
  {{- else -}}
    {{- fail (printf "config.types.%s.tls.mode %q is invalid (must be \"none\", \"certResolver\", or \"secretName\")" $name $mode) -}}
  {{- end -}}
{{- end -}}
{{- end }}
