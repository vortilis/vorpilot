{{/*
Shared helpers of the vpce chart: labels, image references, the namespace's
in-cluster addresses, and the checks of the required values.
*/}}

{{/* Labels of every resource; the component's name comes as the argument's first item. */}}
{{- define "vpce.labels" -}}
{{- $root := index . 1 -}}
app.kubernetes.io/name: {{ index . 0 }}
app.kubernetes.io/instance: {{ $root.Release.Name }}
app.kubernetes.io/part-of: vorpilot
app.kubernetes.io/version: {{ $root.Chart.AppVersion | replace "+" "_" | quote }}
app.kubernetes.io/managed-by: {{ $root.Release.Service }}
helm.sh/chart: {{ printf "%s-%s" $root.Chart.Name $root.Chart.Version | replace "+" "_" }}
{{- end -}}

{{/* The selector of a component's pods: stable across upgrades. */}}
{{- define "vpce.selector" -}}
app.kubernetes.io/name: {{ index . 0 }}
app.kubernetes.io/instance: {{ (index . 1).Release.Name }}
{{- end -}}

{{/* repository:tag of an image block; an empty tag is the chart's appVersion. */}}
{{- define "vpce.image" -}}
{{- $image := index . 0 -}}
{{- printf "%s:%s" $image.repository (default (index . 1).Chart.AppVersion $image.tag) -}}
{{- end -}}

{{/* A Service of this namespace by its full in-cluster name. */}}
{{- define "vpce.address" -}}
{{- printf "%s.%s.svc.%s" (index . 0) (index . 1).Release.Namespace (index . 1).Values.clusterDomain -}}
{{- end -}}

{{/* The Envoy Gateway proxy Deployment of the chart's Gateway, by the name EnvoyProxy pins. */}}
{{- define "vpce.gatewayProxy" -}}
{{- printf "envoy-%s-vpce" .Release.Namespace -}}
{{- end -}}

{{/* The container hardening every pod but the web UI's takes (the restricted Pod Security profile). */}}
{{- define "vpce.containerSecurity" -}}
allowPrivilegeEscalation: false
readOnlyRootFilesystem: true
capabilities:
  drop: [ALL]
{{- end -}}

{{/* The Secret with the OIDC client's secret and the cookie secret. */}}
{{- define "vpce.oidcSecret" -}}
{{- default "oauth2-proxy" .Values.oidc.existingSecret -}}
{{- end -}}

{{/* The Gateway the route attaches to, and its listener. */}}
{{- define "vpce.parentRef" -}}
{{- if .Values.gateway.create -}}
name: vpce
namespace: {{ .Release.Namespace }}
sectionName: https
{{- else -}}
name: {{ required "gateway.parentRef.name is required when gateway.create is false" .Values.gateway.parentRef.name }}
namespace: {{ default .Release.Namespace .Values.gateway.parentRef.namespace }}
{{- with .Values.gateway.parentRef.sectionName }}
sectionName: {{ . }}
{{- end }}
{{- end -}}
{{- end -}}

{{/*
vpce.durationMs — (list key value): a Gateway API Duration ("30s", "1m30s",
"500ms"; the format Envoy Gateway's fields take) in milliseconds. Anything
else stops the render naming the key, before Envoy Gateway refuses the policy.
*/}}
{{- define "vpce.durationMs" -}}
{{- $key := index . 0 -}}
{{- $value := index . 1 | toString -}}
{{- if not (regexMatch "^([0-9]{1,5}(h|m|s|ms)){1,4}$" $value) -}}
{{- fail (printf "%s must be a duration such as 30s or 1m30s, not %q" $key $value) -}}
{{- end -}}
{{- $units := dict "h" 3600000 "m" 60000 "s" 1000 "ms" 1 -}}
{{- $total := 0 -}}
{{- /* ms before m: RE2 takes the first alternative that matches. */ -}}
{{- range regexFindAll "[0-9]+(ms|h|m|s)" $value -1 -}}
{{- /* atoi, not int: int reads a leading zero as octal ("030s" → 24 s). */ -}}
{{- $total = add $total (mul (regexFind "^[0-9]+" . | atoi) (get $units (regexReplaceAll "^[0-9]+" . ""))) -}}
{{- end -}}
{{- $total -}}
{{- end -}}

{{/*
vpce.clientKeepalive — the HTTP/2 PING keepalive toward browsers as YAML
({interval, timeout}), empty when off. Envoy Gateway refuses a timeout that is
not below the interval, so the render stops on it here. Read with dig: values
from an older chart without the block keep it on with the defaults.
*/}}
{{- define "vpce.clientKeepalive" -}}
{{- $keepalive := dig "clientKeepalive" dict .Values.gateway.envoyGateway -}}
{{- if dig "enabled" true $keepalive -}}
{{- $interval := dig "interval" "30s" $keepalive -}}
{{- $timeout := dig "timeout" "29s" $keepalive -}}
{{- $intervalMs := include "vpce.durationMs" (list "gateway.envoyGateway.clientKeepalive.interval" $interval) | int -}}
{{- $timeoutMs := include "vpce.durationMs" (list "gateway.envoyGateway.clientKeepalive.timeout" $timeout) | int -}}
{{- if ge $timeoutMs $intervalMs -}}
{{- fail (printf "gateway.envoyGateway.clientKeepalive.timeout (%s) must be below its interval (%s): Envoy Gateway refuses the policy otherwise. Values of an older chart (helm upgrade --reuse-values) carry 30s/30s: set the timeout to 29s" $timeout $interval) -}}
{{- end -}}
interval: {{ $interval }}
timeout: {{ $timeout }}
{{- end -}}
{{- end -}}

{{/*
The required values, checked once (scout.yaml includes it): a missing one stops
the install with what to set instead of rendering a sign-in that cannot work.
*/}}
{{- define "vpce.validate" -}}
{{- $_ := required "gateway.hostname is required: the UI's DNS name" .Values.gateway.hostname -}}
{{- $_ := required "oidc.issuerUrl is required: your identity provider's issuer URL" .Values.oidc.issuerUrl -}}
{{- $_ := required "oidc.clientId is required: the OIDC client of this installation" .Values.oidc.clientId -}}
{{- if not .Values.oidc.existingSecret -}}
{{- if not (and .Values.oidc.clientSecret .Values.oidc.cookieSecret) -}}
{{- fail "set oidc.existingSecret (a Secret with client-secret and cookie-secret), or both oidc.clientSecret and oidc.cookieSecret" -}}
{{- end -}}
{{- if not (has (len .Values.oidc.cookieSecret) (list 16 24 32 44)) -}}
{{- fail "oidc.cookieSecret must be 16, 24 or 32 bytes, or 32 bytes in base64 (44 characters)" -}}
{{- end -}}
{{- end -}}
{{- if and (not .Values.oidc.allowedGroups) (not .Values.oidc.allowAnyUser) -}}
{{- fail "oidc.allowedGroups is required: the groups whose members get in (or oidc.allowAnyUser: true to let in every user the provider signs in)" -}}
{{- end -}}
{{- if and .Values.oidc.allowedGroups .Values.oidc.allowAnyUser -}}
{{- fail "set oidc.allowedGroups or oidc.allowAnyUser, not both" -}}
{{- end -}}
{{- $endpoints := list .Values.oidc.endpoints.login .Values.oidc.endpoints.redeem .Values.oidc.endpoints.jwks | compact -}}
{{- if and $endpoints (ne (len $endpoints) 3) -}}
{{- fail "oidc.endpoints: set login, redeem and jwks together, or none" -}}
{{- end -}}
{{- $access := .Values.scout.clusterAccess -}}
{{- if and (eq $access.inCluster.enabled false) (not $access.kubeconfigSecret) -}}
{{- fail "Scout has no cluster: keep scout.clusterAccess.inCluster.enabled, or set scout.clusterAccess.kubeconfigSecret" -}}
{{- end -}}
{{- if $access.kubeconfigKey -}}
{{- fail "scout.clusterAccess.kubeconfigKey is gone: the clusters Secret holds a gzip-compressed kubeconfig under kubeconfig.gz, which deploy/add-clusters.sh writes; the installation's own cluster now stays next to it" -}}
{{- end -}}
{{- /* Scout refuses anything else at start, case included; refuse it here instead of a crash loop. */ -}}
{{- if not (has .Values.scout.logLevel (list "DEBUG" "INFO" "WARN" "ERROR")) -}}
{{- fail (printf "scout.logLevel must be DEBUG, INFO, WARN or ERROR, not %q" (toString .Values.scout.logLevel)) -}}
{{- end -}}
{{- with .Values.scout.logFormat -}}
{{- if not (has . (list "json" "text" "colored")) -}}
{{- fail (printf "scout.logFormat must be json, text or colored, not %q" (toString .)) -}}
{{- end -}}
{{- end -}}
{{- end -}}
