{{/* Names are prefixed with the release name so two releases can share a namespace. */}}
{{- define "dsdn.name" -}}{{ .Release.Name }}{{- end -}}
{{- define "dsdn.labels" -}}
app.kubernetes.io/instance: {{ .Release.Name }}
app.kubernetes.io/part-of: dsdn
app.kubernetes.io/managed-by: {{ .Release.Service }}
{{- end -}}
{{- define "dsdn.selector" -}}
app.kubernetes.io/name: {{ .name }}
app.kubernetes.io/instance: {{ .root.Release.Name }}
{{- end -}}
{{/* A secret value that is made once and kept across upgrades. */}}
{{- define "dsdn.keep" -}}
{{- $s := lookup "v1" "Secret" .root.Release.Namespace .secret -}}
{{- if and $s (hasKey $s.data .key) -}}{{ index $s.data .key | b64dec }}{{- else -}}{{ randAlphaNum 40 }}{{- end -}}
{{- end -}}
{{- define "dsdn.natsUrl" -}}tls://{{ include "dsdn.name" . }}-nats:4222{{- end -}}
{{- define "dsdn.tlsArgs" -}}
- -tls-ca
- /certs/ca.crt
- -tls-cert
- /certs/tls.crt
- -tls-key
- /certs/tls.key
{{- end -}}
