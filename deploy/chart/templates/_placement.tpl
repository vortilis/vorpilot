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
vpce.checkSourceRanges — (list key ranges): stops the render on what Envoy
Gateway 1.10 refuses at admission in an EnvoyProxy (more than 64 entries, an
entry that is not a CIDR). The refusal rejects the whole EnvoyProxy, and the
proxy would lose its name, placement and address along with the ranges.
*/}}
{{- define "vpce.checkSourceRanges" -}}
{{- $key := index . 0 -}}
{{- $ranges := index . 1 | default list -}}
{{- if gt (len $ranges) 64 -}}
{{- fail (printf "%s takes at most 64 entries (Envoy Gateway refuses more), not %d" $key (len $ranges)) -}}
{{- end -}}
{{- $cidr := include "vpce.cidrPattern" . -}}
{{- range $ranges -}}
{{- if not (regexMatch $cidr (toString .)) -}}
{{- fail (printf "%s: %q is not a CIDR (e.g. 203.0.113.0/24)" $key (toString .)) -}}
{{- end -}}
{{- end -}}
{{- end -}}

{{/*
vpce.cidrPattern — an IPv4 or IPv6 CIDR as RE2: dotted quads, or 1–4 hex digits
per group with at most one "::" and at most eight groups (IPv4-embedded IPv6
forms are left out).
*/}}
{{- define "vpce.cidrPattern" -}}
{{- $octet := "(25[0-5]|2[0-4][0-9]|1[0-9]{2}|[1-9]?[0-9])" -}}
{{- $ipv4 := printf "%s(\\.%s){3}/([0-9]|[12][0-9]|3[0-2])" $octet $octet -}}
{{- $h := "[0-9a-fA-F]{1,4}" -}}
{{- $forms := list
  (printf "(%s:){7}%s" $h $h)
  (printf "(%s:){1,7}:" $h)
  (printf "(%s:){1,6}:%s" $h $h)
  (printf "(%s:){1,5}(:%s){1,2}" $h $h)
  (printf "(%s:){1,4}(:%s){1,3}" $h $h)
  (printf "(%s:){1,3}(:%s){1,4}" $h $h)
  (printf "(%s:){1,2}(:%s){1,5}" $h $h)
  (printf "%s:(:%s){1,6}" $h $h)
  (printf ":((:%s){1,7}|:)" $h) -}}
{{- $ipv6 := printf "(%s)/([0-9]|[1-9][0-9]|1[01][0-9]|12[0-8])" (join "|" $forms) -}}
{{- printf "^(%s|%s)$" $ipv4 $ipv6 -}}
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
{{- include "vpce.checkSourceRanges" (list "gateway.envoyService.loadBalancerSourceRanges" $service.loadBalancerSourceRanges) -}}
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
