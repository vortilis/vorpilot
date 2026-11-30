#!/usr/bin/env bash
# check.sh — the chart's checks (make chart-check): helm lint with every values
# file of ci/; the render without the required values, without any cluster for
# Scout or with the removed kubeconfigKey must stop and say why; Scout's
# KUBECONFIG of each case (its own cluster first, kept when values from an older
# chart lack inCluster.enabled); the log settings (format, /ping, Envoy's
# access log); pod placement and extraEnv of the placement
# case; and each ci/<name>-values.yaml must render
# exactly the resources listed in ci/<name>.names ("Kind name namespace" per
# line). A resource added, removed or renamed shows up as a diff; update the
# list with `deploy/chart/ci/check.sh --update`. Needs helm.
set -euo pipefail

CHART="$(cd "$(dirname "$0")/.." && pwd)"
CI="$CHART/ci"
NAMESPACE=vp-ce
update=false
[ "${1:-}" != "--update" ] || update=true

# "Kind name namespace" of every document helm template prints, in its order.
names() {
  awk '
    function flush() { if (kind != "") print kind, name, (namespace == "" ? "-" : namespace) }
    /^---/ { flush(); kind = ""; name = ""; namespace = ""; meta = 0; next }
    /^kind: / { kind = $2; next }
    /^metadata:/ { meta = 1; next }
    /^[^ #]/ { meta = 0 }
    meta && /^  name: / && name == "" { name = $2 }
    meta && /^  namespace: / && namespace == "" { namespace = $2 }
    END { flush() }
  '
}

fail=0
for values in "$CI"/*-values.yaml; do
  out="$(helm lint --quiet "$CHART" -f "$values" 2>&1)" || { echo "✗ helm lint with $(basename "$values"):"; echo "$out"; fail=1; }
done

if out="$(helm template vpce "$CHART" -n "$NAMESPACE" 2>&1)"; then
  echo "✗ the chart renders without its required values"; fail=1
elif ! grep -q "gateway.hostname is required" <<<"$out"; then
  echo "✗ the render without values fails without naming what to set: $out"; fail=1
fi
# The sign-in is a gate: without the groups that get in (or an explicit
# allowAnyUser) nothing renders.
if out="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" --set oidc.allowedGroups=null 2>&1)"; then
  echo "✗ the chart renders without oidc.allowedGroups or oidc.allowAnyUser"; fail=1
elif ! grep -q "oidc.allowedGroups is required" <<<"$out"; then
  echo "✗ the render without allowed groups fails without naming them: $out"; fail=1
fi
# Scout needs a cluster: its own or the clusters of a Secret.
if out="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" --set scout.clusterAccess.inCluster.enabled=false 2>&1)"; then
  echo "✗ the chart renders without any cluster for Scout"; fail=1
elif ! grep -q "Scout has no cluster" <<<"$out"; then
  echo "✗ the render without clusters fails without saying so: $out"; fail=1
fi
# The plain kubeconfig key of chart 0.8.5 is gone: say so instead of a pod
# waiting for a key that is not in its Secret.
if out="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/full-values.yaml" --set scout.clusterAccess.kubeconfigKey=kubeconfig 2>&1)"; then
  echo "✗ the chart renders with the removed kubeconfigKey"; fail=1
elif ! grep -q "kubeconfigKey is gone" <<<"$out"; then
  echo "✗ the render with kubeconfigKey fails without saying why: $out"; fail=1
fi
# Its kubeconfig lists what it has: its own cluster first.
kubeconfig_env() {
  helm template vpce "$CHART" -n "$NAMESPACE" "$@" | awk '/^  KUBECONFIG: / { print $2 }'
}
for case_kubeconfig in \
  "minimal|\"/etc/scout/in-cluster/kubeconfig\"" \
  "full|\"/etc/scout/in-cluster/kubeconfig:/etc/scout/clusters/kubeconfig\"" \
  "clusters-only|\"/etc/scout/clusters/kubeconfig\""; do
  case_name="${case_kubeconfig%%|*}"
  want="${case_kubeconfig#*|}"
  got="$(kubeconfig_env -f "$CI/$case_name-values.yaml")"
  [ "$got" = "$want" ] || { echo "✗ $case_name: KUBECONFIG is $got, want $want"; fail=1; }
done
got="$(kubeconfig_env -f "$CI/full-values.yaml" --set scout.clusterAccess.inCluster.enabled=null)"
[ "$got" = '"/etc/scout/in-cluster/kubeconfig:/etc/scout/clusters/kubeconfig"' ] ||
  { echo "✗ values without inCluster.enabled (an older chart's) drop the own cluster: KUBECONFIG is $got"; fail=1; }

# Artifact Hub: off unless asked (values from an older chart lack the key).
artifact_hub() {
  helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" "$@" | awk '/^  SCOUT_HELM_ARTIFACT_HUB: / { print $2 }'
}
for case_hub in "|" "--set scout.artifactHub.enabled=true|\"true\"" "--set scout.artifactHub=null|"; do
  args="${case_hub%%|*}"
  want="${case_hub#*|}"
  # shellcheck disable=SC2086 # the case's arguments split on purpose
  got="$(artifact_hub $args)"
  [ "$got" = "$want" ] || { echo "✗ Artifact Hub: SCOUT_HELM_ARTIFACT_HUB is '$got' with '$args', want '$want'"; fail=1; }
done

# Pull Secrets: every pod gets them, the Envoy Gateway proxy included (a name or
# {name: …}); none by default; an entry without a name stops the render.
minimal_default="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml")"
pulled="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" --set 'imagePullSecrets[0]=reg' --set-json 'imagePullSecrets[1]={"name":"two"}')"
pods="$(grep -cE '^kind: (Deployment|EnvoyProxy)$' <<<"$pulled")"
with="$(grep -c 'imagePullSecrets:' <<<"$pulled")"
[ "$pods" -gt 0 ] && [ "$with" = "$pods" ] || { echo "✗ pull Secrets: $with of $pods pod specs carry imagePullSecrets"; fail=1; }
[ "$(grep -c -- '- name: two' <<<"$pulled")" = "$pods" ] || { echo "✗ pull Secrets: the {name: …} form is not rendered in every pod spec"; fail=1; }
! grep -q 'imagePullSecrets:' <<<"$minimal_default" || { echo "✗ pull Secrets: rendered without any set"; fail=1; }
if out="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" --set-json 'imagePullSecrets=[{"nam":"x"}]' 2>&1)"; then
  echo "✗ pull Secrets: an entry without a name renders"; fail=1
elif ! grep -q "each entry is a Secret name" <<<"$out"; then
  echo "✗ pull Secrets: an entry without a name fails without saying why: $out"; fail=1
fi

# Logs: Scout writes JSON unless told otherwise (also for values from an older
# chart without logFormat), oauth2-proxy leaves out the probe's /ping and the
# per-call checks, and
# Envoy's access log follows envoy.accessLog (unset counts as on).
log_format() {
  helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" "$@" | awk '/^  SCOUT_LOG_FORMAT: / { print $2 }'
}
for case_format in "|\"json\"" "--set scout.logFormat=text|\"text\"" "--set scout.logFormat=null|\"json\""; do
  args="${case_format%%|*}"
  want="${case_format#*|}"
  # shellcheck disable=SC2086 # the case's arguments split on purpose
  got="$(log_format $args)"
  [ "$got" = "$want" ] || { echo "✗ logs: SCOUT_LOG_FORMAT is $got with '$args', want $want"; fail=1; }
done
minimal="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml")"
grep -q -- '- --silence-ping-logging=true' <<<"$minimal" || { echo "✗ logs: oauth2-proxy logs the probe's /ping"; fail=1; }
grep -q -- '- --request-logging=false' <<<"$minimal" || { echo "✗ logs: oauth2-proxy logs Envoy's check of every API call"; fail=1; }
grep -q 'envoy.access_loggers.stdout' <<<"$minimal" || { echo "✗ logs: Envoy's access log is off by default"; fail=1; }
# Renders go into variables first: grep -q exits at its first match, and helm
# writing into the closed pipe would fail the pipeline under pipefail.
no_access_log="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" --set envoy.accessLog=false)"
! grep -q 'access_log' <<<"$no_access_log" || { echo "✗ logs: envoy.accessLog=false keeps Envoy's access log"; fail=1; }
older_values="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" --set envoy.accessLog=null)"
grep -q 'envoy.access_loggers.stdout' <<<"$older_values" ||
  { echo "✗ logs: values without envoy.accessLog (an older chart's) lose Envoy's access log"; fail=1; }
# Scout refuses another level or format at start (case included): the render
# must stop first and name the value.
for case_bad in "scout.logLevel=info|scout.logLevel must be" "scout.logFormat=JSON|scout.logFormat must be"; do
  if out="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/minimal-values.yaml" --set "${case_bad%%|*}" 2>&1)"; then
    echo "✗ logs: the chart renders with ${case_bad%%|*}"; fail=1
  elif ! grep -q "${case_bad#*|}" <<<"$out"; then
    echo "✗ logs: ${case_bad%%|*} fails without naming the value: $out"; fail=1
  fi
done

# Pod placement: every pod takes the global scheduling, a component's own wins
# per field, extraEnv lands in its container; the proxy pod takes no
# priorityClassName (EnvoyProxy has none) and keeps Envoy Gateway's own
# Deployment name unless the VPA needs a fixed one.
doc() {
  awk -v want_kind="$1" -v want_name="$2" '
    function flush() { if (kind == want_kind && name == want_name) printf "%s", buf }
    /^---/ { flush(); buf = ""; kind = ""; name = ""; next }
    { buf = buf $0 "\n" }
    /^kind: / { kind = $2 }
    /^  name: / && name == "" { name = $2 }
    END { flush() }
  '
}
placement="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/placement-values.yaml")"
for deployment in scout frontend envoy oauth2-proxy; do
  spec="$(doc Deployment "$deployment" <<<"$placement")"
  want_pool=hub
  [ "$deployment" != scout ] || want_pool=scout
  grep -q '^      priorityClassName: "hub-critical"$' <<<"$spec" || { echo "✗ placement: $deployment lacks the global priorityClassName"; fail=1; }
  grep -q '^          key: dedicated$' <<<"$spec" || { echo "✗ placement: $deployment lacks the global toleration"; fail=1; }
  if [ "$(grep -c '^        pool: ' <<<"$spec")" != 1 ] || ! grep -q "^        pool: $want_pool\$" <<<"$spec"; then
    echo "✗ placement: $deployment's nodeSelector is not pool: $want_pool"; fail=1
  fi
done
grep -q 'name: GOMEMLIMIT' <<<"$(doc Deployment scout <<<"$placement")" || { echo "✗ placement: Scout lacks its extraEnv"; fail=1; }
grep -q 'name: OAUTH2_PROXY_SESSION_COOKIE_MINIMAL' <<<"$(doc Deployment oauth2-proxy <<<"$placement")" ||
  { echo "✗ placement: oauth2-proxy lacks its extraEnv"; fail=1; }
proxy="$(doc EnvoyProxy vpce <<<"$placement")"
grep -q '^            pool: hub$' <<<"$proxy" || { echo "✗ placement: the proxy pod lacks the global nodeSelector"; fail=1; }
! grep -q 'priorityClassName' <<<"$proxy" || { echo "✗ placement: the proxy pod got a priorityClassName"; fail=1; }
! grep -q '^        name: ' <<<"$proxy" || { echo "✗ placement: the proxy Deployment is renamed without the VPA"; fail=1; }
grep -q '^        loadBalancerIP: "10.0.0.5"$' <<<"$proxy" || { echo "✗ placement: the proxy Service lacks its loadBalancerIP"; fail=1; }
grep -q '^      kind: EnvoyProxy$' <<<"$(doc Gateway vpce <<<"$placement")" ||
  { echo "✗ placement: the Gateway does not point at the EnvoyProxy"; fail=1; }
grep -q '^        name: envoy-vp-ce-vpce$' <<<"$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$CI/full-values.yaml" | doc EnvoyProxy vpce)" ||
  { echo "✗ the VPA's proxy Deployment lost its fixed name"; fail=1; }

for values in "$CI"/*-values.yaml; do
  case_name="$(basename "$values" -values.yaml)"
  expected="$CI/$case_name.names"
  actual="$(helm template vpce "$CHART" -n "$NAMESPACE" -f "$values" | names)"
  if [ "$update" = true ]; then
    printf '%s\n' "$actual" >"$expected"
  elif ! diff -u "$expected" <(printf '%s\n' "$actual"); then
    echo "✗ $case_name renders other resources than ci/$case_name.names"; fail=1
  fi
done

[ "$fail" = 0 ] && echo "✓ the chart lints and renders the expected resources"
exit "$fail"
