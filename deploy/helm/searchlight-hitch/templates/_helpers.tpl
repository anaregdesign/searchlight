{{- define "searchlight.labels" -}}
app.kubernetes.io/name: {{ .Chart.Name }}
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end }}

{{- define "searchlight.storeHost" -}}
{{- printf "%s-store-%d-0.%s-peer.%s.svc.%s" .root.Release.Name .id .root.Release.Name .root.Release.Namespace .root.Values.clusterDomain -}}
{{- end }}

{{- define "searchlight.seeds" -}}
{{- $seeds := list -}}
{{- range $id := list 1 2 3 -}}
{{- $host := include "searchlight.storeHost" (dict "root" $ "id" $id) -}}
{{- $seeds = append $seeds (printf "%d=https://%s:8443" $id $host) -}}
{{- end -}}
{{- join "," $seeds -}}
{{- end }}

{{- define "searchlight.gatewayHost" -}}
{{- printf "%s-gateway.%s.svc.%s" .Release.Name .Release.Namespace .Values.clusterDomain -}}
{{- end }}

{{- define "searchlight.identity" -}}
{{- ternary "client" "coordinator" (eq .Values.hitch.mode "gateway") -}}
{{- end }}

{{- define "searchlight.hitchEnv" -}}
- name: SEARCHLIGHT_HITCH_MODE
  value: {{ .Values.hitch.mode | quote }}
{{- if eq .Values.hitch.mode "gateway" }}
- name: SEARCHLIGHT_HITCH_ENDPOINT
  value: {{ if .Values.hitch.external }}{{ required "Set hitch.endpoint for an external Gateway" .Values.hitch.endpoint | quote }}{{ else }}{{ printf "https://%s:8443" (include "searchlight.gatewayHost" .) | quote }}{{ end }}
{{- else }}
- name: SEARCHLIGHT_HITCH_SEEDS
  {{- if .Values.hitch.external }}
  {{- if ne (len .Values.hitch.seeds) 3 }}{{ fail "External Direct mode requires exactly three hitch.seeds" }}{{ end }}
  value: {{ .Values.hitch.seeds | toJson | quote }}
  {{- else }}
  {{- $urls := list }}
  {{- range $id := list 1 2 3 }}
  {{- $host := include "searchlight.storeHost" (dict "root" $ "id" $id) }}
  {{- $urls = append $urls (printf "https://%s:8443" $host) }}
  {{- end }}
  value: {{ $urls | toJson | quote }}
  {{- end }}
{{- end }}
- {name: SEARCHLIGHT_HITCH_CERT_FILE, value: /tls/hitch/cert.pem}
- {name: SEARCHLIGHT_HITCH_KEY_FILE, value: /tls/hitch/key.pem}
- {name: SEARCHLIGHT_HITCH_CA_FILE, value: /tls/hitch/ca.pem}
- name: SEARCHLIGHT_INDEXES
  value: {{ .Values.indexes | toJson | replace "$" "$$" | quote }}
{{- end }}

{{- define "searchlight.podSecurity" -}}
automountServiceAccountToken: false
securityContext:
  runAsNonRoot: true
  runAsUser: 65532
  runAsGroup: 65532
  fsGroup: 65532
  seccompProfile:
    type: RuntimeDefault
{{- end }}

{{- define "searchlight.containerSecurity" -}}
securityContext:
  allowPrivilegeEscalation: false
  readOnlyRootFilesystem: true
  capabilities:
    drop: ["ALL"]
{{- end }}
