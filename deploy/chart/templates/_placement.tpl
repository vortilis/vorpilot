{{/*
_placement.tpl — where the pods run and what they get on top of the chart's own
settings: the scheduling fields (global `scheduling` and each component's own),
the pull Secrets of every pod (`imagePullSecrets`),
each component's `extraEnv`, and the Service of the Envoy Gateway proxy
(`gateway.envoyService`).
*/}}

{{/*
vpce.podScheduling — nodeSelector, tolerations, affinity,
topologySpreadConstraints and priorityClassName of a pod spec, and the
global `imagePullSecrets` (every pod pulls with them, the Envoy Gateway proxy
included). Args: (list <component values> <root> [<fields>]). Per field, the
component's `scheduling` wins over the global `scheduling`; a field is
replaced, never merged. `fields` limits the scheduling set (an Envoy Gateway
proxy pod has no priorityClassName). Renders nothing when nothing is set.
Indent with nindent at the pod spec's level.
*/}}
{{- define "vpce.podScheduling" -}}
{{- $component := index . 0 | default dict -}}
{{- $root := index . 1 -}}
{{- $fields := list "priorityClassName" "nodeSelector" "tolerations" "affinity" "topologySpreadConstraints" -}}
{{- if gt (len .) 2 }}{{ $fields = index . 2 }}{{ end -}}
{{- $own := $component.scheduling | default dict -}}
{{- $global := $root.Values.scheduling | default dict -}}
{{- range $key := $fields }}
{{- $value := get $own $key | default (get $global $key) }}
{{- if $value }}
{{- if kindIs "string" $value }}
{{ $key }}: {{ $value | quote }}
{{- else }}
{{ $key }}:
{{- toYaml $value | nindent 2 }}
{{- end }}
{{- end }}
{{- end }}
{{- include "vpce.imagePullSecrets" $root }}
{{- end -}}

{{/*
vpce.imagePullSecrets — the pod spec's imagePullSecrets from the global
`imagePullSecrets`: each a Secret name or {name: …}. Nothing when empty.
*/}}
{{- define "vpce.imagePullSecrets" -}}
{{- $secrets := list -}}
{{- range .Values.imagePullSecrets | default list }}
{{- $name := "" }}
{{- if kindIs "string" . }}{{ $name = . }}{{ else if kindIs "map" . }}{{ $name = get . "name" }}{{ end }}
{{- if not $name }}{{ fail "imagePullSecrets: each entry is a Secret name or {name: <Secret>}" }}{{ end }}
{{- $secrets = append $secrets (dict "name" $name) }}
{{- end }}
{{- with $secrets }}
imagePullSecrets:
{{- toYaml . | nindent 2 }}
{{- end }}
{{- end -}}

{{/* vpce.proxyPodFields — the scheduling fields an Envoy Gateway proxy pod takes. */}}
{{- define "vpce.proxyPodFields" -}}
{{- list "nodeSelector" "tolerations" "affinity" "topologySpreadConstraints" | toJson -}}
{{- end -}}

{{/* vpce.proxyPlacement — the proxy pod's scheduling fields (gateway.scheduling over the global one). */}}
{{- define "vpce.proxyPlacement" -}}
{{- include "vpce.podScheduling" (list .Values.gateway . (include "vpce.proxyPodFields" . | fromJsonArray)) | trim -}}
{{- end -}}

{{/*
vpce.envoyProxy — "true" when the chart renders the EnvoyProxy and points its
Gateway at it: a fixed proxy Deployment name for the VPA, the proxy pods'
placement, or its Service settings.
*/}}
{{- define "vpce.envoyProxy" -}}
{{- $service := include "vpce.envoyService" .Values.gateway.envoyService | trim -}}
{{- if and .Values.gateway.envoyGateway.enabled .Values.gateway.create (or .Values.vpa.enabled (include "vpce.proxyPlacement" .) $service) -}}
true
{{- end -}}
{{- end -}}

{{/*
vpce.extraEnv — a component's `extraEnv` (a list of container env entries),
appended after the chart's own. Indent with nindent at the env list's level.
*/}}
{{- define "vpce.extraEnv" -}}
{{- with .extraEnv }}
{{- toYaml . }}
{{- end }}
{{- end -}}

{{/*
vpce.envoyService — the Envoy Gateway proxy's Service (EnvoyProxy
spec.provider.kubernetes.envoyService): loadBalancerIP,
loadBalancerSourceRanges and annotations. Gateway `addresses` become Service
externalIPs, which clusters with DenyServiceExternalIPs (GKE) refuse;
loadBalancerIP pins the address there. Indent with nindent under kubernetes:.
*/}}
{{- define "vpce.envoyService" -}}
{{- $service := . | default dict -}}
{{- if or $service.loadBalancerIP $service.loadBalancerSourceRanges $service.annotations }}
envoyService:
  {{- with $service.loadBalancerIP }}
  loadBalancerIP: {{ . | quote }}
  {{- end }}
  {{- with $service.loadBalancerSourceRanges }}
  loadBalancerSourceRanges:
    {{- toYaml . | nindent 4 }}
  {{- end }}
  {{- with $service.annotations }}
  annotations:
    {{- toYaml . | nindent 4 }}
  {{- end }}
{{- end }}
{{- end -}}
