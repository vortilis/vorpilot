#!/usr/bin/env bash
# add-clusters.sh — adds clusters of your kubeconfig to a VorPilot Server CE
# installation (the chart in deploy/chart), lists and removes them.
#
# The installation keeps them in a Secret of its namespace, gzip-compressed
# under the key kubeconfig.gz; the chart unpacks it next to the installation's
# own cluster. This script reads that Secret, changes it and writes it back,
# then restarts Scout, which reads its clusters when it starts.
#
#   add-clusters.sh [options] CONTEXT...           add or replace contexts of your kubeconfig
#   add-clusters.sh [options] --remove CONTEXT...  remove them (remove-clusters.sh does the same)
#   add-clusters.sh [options] --list               list the installation's clusters
#
# Options:
#   --context NAME       the kubectl context of the cluster Server CE runs in (default: the current one)
#   -n, --namespace NS   the installation's namespace (default: vp-ce)
#   --secret NAME        the Secret (default: vpce-clusters)
#   --service-account    for each CONTEXT, create a ServiceAccount on its cluster and give Server CE
#                        that account's token instead of your credentials — for contexts whose
#                        credentials do not work inside a pod (exec plugins such as cloud CLIs,
#                        sign-in providers). Shows what it creates and asks you to type "yes".
#   --role ROLE          with --service-account: the ClusterRole the account is bound to:
#                        view (default; read-only, no Secrets), edit (changes and exec in every
#                        namespace, no RBAC), admin (edit plus RBAC inside namespaces; no cluster-wide
#                        resources such as nodes, namespaces, CRDs) or cluster-admin (full control)
#   --sa-namespace NS    with --service-account: the account's namespace on that cluster (default: vorpilot-ce)
#   --sa-name NAME       with --service-account: the account's name (default: vorpilot-ce)
#   --accept-long-lived-token
#                        with --service-account: you agree to the long-lived token without being
#                        asked (needed without a terminal)
#   -h, --help
#
# A context is written into the Secret under its own name, with its credentials
# embedded: a token or a client certificate. Refused: contexts whose server is
# on this machine (Scout runs in a pod, where localhost is the pod), and users
# that impersonate someone (the impersonation would be lost). Every check runs
# before anything is created on a cluster. Needs kubectl, gzip and base64.
set -euo pipefail

target_context=""
namespace="vp-ce"
secret="vpce-clusters"
mode="add"
service_account=false
sa_options=false
role="view"
sa_namespace="vorpilot-ce"
sa_name="vorpilot-ce"
accept_token=false
contexts=()

usage() {
  sed -n '2,/^set -euo/p' "$0" | sed '$d' | sed -E 's/^# ?//'
}

die() {
  echo "error: $*" >&2
  exit 1
}

while [ $# -gt 0 ]; do
  case "$1" in
    --context) target_context="${2:?--context needs a value}"; shift 2 ;;
    -n | --namespace) namespace="${2:?--namespace needs a value}"; shift 2 ;;
    --secret) secret="${2:?--secret needs a value}"; shift 2 ;;
    --remove) mode="remove"; shift ;;
    --list) mode="list"; shift ;;
    --service-account) service_account=true; shift ;;
    --role) role="${2:?--role needs a value}"; sa_options=true; shift 2 ;;
    --sa-namespace) sa_namespace="${2:?--sa-namespace needs a value}"; sa_options=true; shift 2 ;;
    --sa-name) sa_name="${2:?--sa-name needs a value}"; sa_options=true; shift 2 ;;
    --accept-long-lived-token) accept_token=true; sa_options=true; shift ;;
    -h | --help) usage; exit 0 ;;
    --) shift; contexts+=("$@"); break ;;
    -*) die "unknown option $1 (see --help)" ;;
    *) contexts+=("$1"); shift ;;
  esac
done

case "$role" in view | edit | admin | cluster-admin) ;; *) die "--role is view, edit, admin or cluster-admin, not $role" ;; esac
if [ "$mode" = list ] && [ ${#contexts[@]} -gt 0 ]; then
  die "--list takes no contexts"
fi
if [ "$mode" = remove ] && [ ${#contexts[@]} -eq 0 ]; then
  die "name the contexts to remove (see remove-clusters.sh --help; add-clusters.sh --list shows them)"
fi
if [ "$mode" = add ] && [ ${#contexts[@]} -eq 0 ]; then
  die "name the contexts to add (see --help)"
fi
if [ "$sa_options" = true ] && [ "$service_account" = false ]; then
  die "--role, --sa-namespace, --sa-name and --accept-long-lived-token go with --service-account"
fi
if [ "$mode" != add ] && [ "$service_account" = true ]; then
  die "--service-account is for adding contexts"
fi

for tool in kubectl gzip base64; do
  command -v "$tool" >/dev/null || die "$tool is not on PATH"
done

if [ -z "$target_context" ]; then
  target_context="$(kubectl config current-context 2>/dev/null)" || die "no current context: pass --context"
fi
# The installation's cluster, through your kubeconfig.
target() { kubectl --context "$target_context" -n "$namespace" "$@"; }

umask 077
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT

# One kubeconfig file's view: KUBECONFIG=<file> kubectl config ...
kubeconfig_of() {
  local file="$1"
  shift
  KUBECONFIG="$file" kubectl config "$@"
}

# Is name $2 a context of kubeconfig file $1?
has_context() {
  local names
  names="$(kubeconfig_of "$1" get-contexts -o name)"
  printf '%s\n' "$names" | grep -qxF -- "$2"
}

# The installation must be there: its Secret is written where Scout reads it.
deployment="$(target get deployment scout --ignore-not-found -o name)"
[ -n "$deployment" ] || die "no Server CE installation (deployment/scout) in namespace $namespace of context $target_context"

# The installation's clusters as they are now (an empty kubeconfig without the Secret).
current="$work/current"
existing="$(target get secret "$secret" --ignore-not-found -o name)"
if [ -n "$existing" ]; then
  data="$(target get secret "$secret" -o 'jsonpath={.data.kubeconfig\.gz}')"
  [ -n "$data" ] || die "Secret $namespace/$secret has no key kubeconfig.gz, or it is empty: it is not one this script made"
  printf '%s' "$data" | base64 --decode | gzip -dc >"$current" ||
    die "Secret $namespace/$secret: kubeconfig.gz is not a gzip-compressed kubeconfig"
else
  printf 'apiVersion: v1\nkind: Config\nclusters: []\nusers: []\ncontexts: []\n' >"$current"
fi

if [ "$mode" = list ]; then
  names="$(kubeconfig_of "$current" get-contexts -o name)"
  if [ -z "$names" ]; then
    echo "No clusters in $namespace/$secret."
    exit 0
  fi
  while IFS= read -r name; do
    server="$(kubeconfig_of "$current" view --raw -o "jsonpath={.clusters[?(@.name==\"$name\")].cluster.server}")"
    printf '%-30s %s\n' "$name" "$server"
  done <<<"$names"
  exit 0
fi

# Removes a name's context, cluster and user from the installation's kubeconfig.
forget() {
  kubeconfig_of "$current" delete-context "$1" >/dev/null 2>&1 || true
  kubeconfig_of "$current" delete-cluster "$1" >/dev/null 2>&1 || true
  kubeconfig_of "$current" delete-user "$1" >/dev/null 2>&1 || true
  ! has_context "$current" "$1" || die "could not remove $1 from the installation's kubeconfig"
}

# Writes the Secret and makes Scout read it (or says how to point the chart at it).
publish() {
  local merged="$1"
  # A Secret holds 1 MiB of data.
  gzip -9c "$merged" >"$work/kubeconfig.gz"
  local size
  size="$(wc -c <"$work/kubeconfig.gz" | tr -d ' ')"
  [ "$size" -le 700000 ] || die "the compressed kubeconfig is $size bytes: too large for a Secret"
  # Server-side apply: a client-side apply would keep a second copy of the
  # credentials in the last-applied annotation, which also caps its size.
  kubectl create secret generic "$secret" -n "$namespace" --from-file="kubeconfig.gz=$work/kubeconfig.gz" \
    --dry-run=client -o yaml | target apply --server-side --force-conflicts --field-manager=add-clusters -f - >/dev/null
  echo "Secret $namespace/$secret holds: $(kubeconfig_of "$merged" get-contexts -o name | tr '\n' ' ')"

  local uses
  uses="$(target get deployment scout \
    -o "jsonpath={.spec.template.spec.volumes[?(@.secret.secretName==\"$secret\")].name}")"
  if [ -n "$uses" ]; then
    target rollout restart deployment/scout >/dev/null
    printf 'Scout restarts to read its clusters: kubectl --context %q -n %q rollout status deployment/scout\n' \
      "$target_context" "$namespace"
  else
    cat <<EOF
The installation does not read this Secret yet. In its values, set
scout.clusterAccess.kubeconfigSecret to $secret, and run helm upgrade with them.
EOF
  fi
}

if [ "$mode" = remove ]; then
  [ -n "$existing" ] || die "Secret $namespace/$secret does not exist: no clusters to remove"
  removed=0
  for ctx in "${contexts[@]}"; do
    if has_context "$current" "$ctx"; then
      forget "$ctx"
      removed=$((removed + 1))
    else
      echo "warning: $ctx is not in $namespace/$secret" >&2
    fi
  done
  if [ "$removed" -eq 0 ]; then
    echo "Nothing to remove."
    exit 0
  fi
  publish "$current"
  exit 0
fi

# ── Adding ──

# The installation's own cluster is in the generated kubeconfig; its name must
# stay its own (the first kubeconfig wins on a name).
own_cluster=""
own="$(target get configmap scout-kubeconfig --ignore-not-found -o 'jsonpath={.data.kubeconfig}')"
if [ -n "$own" ]; then
  printf '%s\n' "$own" >"$work/own"
  own_cluster="$(kubeconfig_of "$work/own" get-contexts -o name)"
fi

# A value as a double-quoted YAML string.
yaml_string() {
  local value="$1"
  value="${value//\\/\\\\}"
  value="${value//\"/\\\"}"
  printf '"%s"' "$value"
}

# The host of a URL, lower-cased, for the localhost check.
url_host() {
  printf '%s' "$1" | sed -E 's#^[A-Za-z]+://##; s#/.*$##; s#^[^@]*@##; s#:[0-9]+$##; s#^\[(.*)\]$#\1#' |
    tr '[:upper:]' '[:lower:]'
}

on_this_machine() {
  case "$(url_host "$1")" in
    localhost | 127.* | 0.0.0.0 | ::1 | :: | ::ffff:127.* | "") return 0 ;;
    *) return 1 ;;
  esac
}

# A field of the single cluster/user/context of a minified kubeconfig.
field() { kubeconfig_of "$1" view --raw -o "jsonpath={$2}"; }

# Every context is checked first, before anything is created anywhere.
available="$(kubectl config get-contexts -o name)"
checked=()
i=0
for ctx in "${contexts[@]}"; do
  case "$ctx" in *'"'* | *\\* | *$'\n'*) die "context name $ctx has a quote, backslash or newline" ;; esac
  printf '%s\n' "$available" | grep -qxF -- "$ctx" || die "context $ctx is not in your kubeconfig"
  for seen in ${checked[@]+"${checked[@]}"}; do
    [ "$seen" != "$ctx" ] || die "context $ctx is named twice"
  done
  [ "$ctx" != "$own_cluster" ] || die "context $ctx: the installation's own cluster has that name; rename the context (kubectl config rename-context)"
  checked+=("$ctx")

  i=$((i + 1))
  src="$work/src-$i"
  kubectl config view --raw --flatten --minify --context "$ctx" >"$src"
  server="$(field "$src" '.clusters[0].cluster.server')"
  proxy="$(field "$src" '.clusters[0].cluster.proxy-url')"
  if on_this_machine "$server"; then
    die "context $ctx: its server ${server:-<none>} is on this machine — Scout runs in a pod, where that address is the pod itself; use an address the pod reaches"
  fi
  if [ -n "$proxy" ] && on_this_machine "$proxy"; then
    die "context $ctx: its proxy $proxy is on this machine, which a pod does not reach"
  fi
  if [ -n "$(field "$src" '.users[0].user.as')$(field "$src" '.users[0].user.as-groups')$(field "$src" '.users[0].user.as-uid')$(field "$src" '.users[0].user.as-user-extra')" ]; then
    die "context $ctx impersonates another user or groups, which the Secret would not carry: Server CE would act with the full credentials"
  fi
  if [ "$service_account" = false ]; then
    exec_cmd="$(field "$src" '.users[0].user.exec.command')"
    provider="$(field "$src" '.users[0].user.auth-provider.name')"
    if [ -n "$exec_cmd" ] || [ -n "$provider" ]; then
      die "context $ctx signs in with ${exec_cmd:-$provider}, which Server CE's image does not have: add it with --service-account"
    fi
    if [ -z "$(field "$src" '.users[0].user.token')$(field "$src" '.users[0].user.client-certificate-data')" ]; then
      die "context $ctx has no embedded token or client certificate (a token file, basic auth or sign-in provider is not carried over): add it with --service-account"
    fi
  fi
done

# Creates (or reuses) a ServiceAccount with a long-lived token on the cluster
# of context $1 after the user's consent, and writes the token to file $3.
service_account_token() {
  local ctx="$1" server="$2" out="$3" binding="$sa_namespace:$sa_name" token_secret="$sa_name-token"
  local on=(kubectl --context "$ctx")
  cat >&2 <<EOF

On the cluster of context "$ctx" ($server) this creates:
  Namespace           $sa_namespace (if it does not exist)
  ServiceAccount      $sa_namespace/$sa_name
  ClusterRoleBinding  $binding -> ClusterRole $role
  Secret              $sa_namespace/$token_secret (type kubernetes.io/service-account-token)
Those that exist already are reused; a binding to another role is replaced, for
every installation that uses this account.

The token in that Secret does not expire: it works until the Secret is deleted.
Kubernetes keeps this kind of token for compatibility and recommends
short-lived ones; Server CE needs one that lasts. Everyone who signs in to this
Server CE works on that cluster with the ClusterRole $role.
To revoke it later:
  kubectl --context $ctx -n $sa_namespace delete secret $token_secret
To remove all of it:
  kubectl --context $ctx delete clusterrolebinding $binding
  kubectl --context $ctx delete namespace $sa_namespace
EOF
  if [ "$role" = cluster-admin ]; then
    cat >&2 <<EOF

cluster-admin is full control of that cluster: everyone who signs in to this
Server CE can read every Secret, change RBAC and delete namespaces and nodes.
EOF
  fi
  if [ "$accept_token" = true ]; then
    echo "Accepted with --accept-long-lived-token." >&2
  elif [ -t 0 ]; then
    local answer=""
    printf 'Type yes to create them: ' >&2
    read -r answer || true
    [ "$answer" = yes ] || die "not created: the answer was not yes"
  else
    die "no terminal to ask: pass --accept-long-lived-token to agree to the long-lived token"
  fi

  "${on[@]}" create namespace "$sa_namespace" --dry-run=client -o yaml | "${on[@]}" apply -f - >/dev/null ||
    die "context $ctx: cannot create namespace $sa_namespace"
  "${on[@]}" -n "$sa_namespace" create serviceaccount "$sa_name" --dry-run=client -o yaml |
    "${on[@]}" apply -f - >/dev/null || die "context $ctx: cannot create ServiceAccount $sa_namespace/$sa_name"
  # A binding's role cannot change: one bound to another role is replaced.
  local bound
  bound="$("${on[@]}" get clusterrolebinding "$binding" --ignore-not-found -o 'jsonpath={.roleRef.name}')" ||
    die "context $ctx: cannot read ClusterRoleBinding $binding"
  if [ -n "$bound" ] && [ "$bound" != "$role" ]; then
    "${on[@]}" delete clusterrolebinding "$binding" >/dev/null || die "context $ctx: cannot replace ClusterRoleBinding $binding"
  fi
  "${on[@]}" create clusterrolebinding "$binding" --clusterrole "$role" \
    --serviceaccount "$sa_namespace:$sa_name" --dry-run=client -o yaml | "${on[@]}" apply -f - >/dev/null ||
    die "context $ctx: cannot create ClusterRoleBinding $binding"
  bound="$("${on[@]}" get clusterrolebinding "$binding" -o 'jsonpath={.roleRef.name}')" ||
    die "context $ctx: cannot read ClusterRoleBinding $binding"
  [ "$bound" = "$role" ] || die "context $ctx: ClusterRoleBinding $binding is bound to $bound, not $role"
  "${on[@]}" -n "$sa_namespace" apply -f - >/dev/null <<EOF || die "context $ctx: cannot create Secret $sa_namespace/$token_secret"
apiVersion: v1
kind: Secret
metadata:
  name: $token_secret
  annotations:
    kubernetes.io/service-account.name: $sa_name
type: kubernetes.io/service-account-token
EOF
  # Kubernetes fills the token in just after the Secret is created.
  local token="" _
  for _ in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20; do
    token="$("${on[@]}" -n "$sa_namespace" get secret "$token_secret" -o 'jsonpath={.data.token}')" ||
      die "context $ctx: cannot read Secret $sa_namespace/$token_secret"
    [ -z "$token" ] || break
    sleep 1
  done
  [ -n "$token" ] || die "context $ctx: the token Secret $sa_namespace/$token_secret was not filled in within 20 s"
  printf '%s' "$token" | base64 --decode >"$out"
}

# Then each context, normalized into its own cluster and user named after
# it, credentials embedded; with --service-account, the account's token.
list="$current"
i=0
for ctx in "${contexts[@]}"; do
  i=$((i + 1))
  src="$work/src-$i"
  if has_context "$current" "$ctx"; then
    echo "Replacing $ctx." >&2
    forget "$ctx"
  fi
  server="$(field "$src" '.clusters[0].cluster.server')"
  token="$(field "$src" '.users[0].user.token')"
  cert="$(field "$src" '.users[0].user.client-certificate-data')"
  key="$(field "$src" '.users[0].user.client-key-data')"
  if [ "$service_account" = true ]; then
    service_account_token "$ctx" "$server" "$work/token-$i"
    token="$(cat "$work/token-$i")"
    cert=""
    key=""
  fi
  ca="$(field "$src" '.clusters[0].cluster.certificate-authority-data')"
  insecure="$(field "$src" '.clusters[0].cluster.insecure-skip-tls-verify')"
  tls_name="$(field "$src" '.clusters[0].cluster.tls-server-name')"
  proxy="$(field "$src" '.clusters[0].cluster.proxy-url')"
  ns="$(field "$src" '.contexts[0].context.namespace')"
  {
    printf 'apiVersion: v1\nkind: Config\nclusters:\n- name: %s\n  cluster:\n    server: %s\n' \
      "$(yaml_string "$ctx")" "$(yaml_string "$server")"
    [ -z "$ca" ] || printf '    certificate-authority-data: %s\n' "$(yaml_string "$ca")"
    [ "$insecure" != true ] || printf '    insecure-skip-tls-verify: true\n'
    [ -z "$tls_name" ] || printf '    tls-server-name: %s\n' "$(yaml_string "$tls_name")"
    [ -z "$proxy" ] || printf '    proxy-url: %s\n' "$(yaml_string "$proxy")"
    printf 'users:\n- name: %s\n  user:\n' "$(yaml_string "$ctx")"
    [ -z "$token" ] || printf '    token: %s\n' "$(yaml_string "$token")"
    if [ -n "$cert" ]; then
      printf '    client-certificate-data: %s\n    client-key-data: %s\n' "$(yaml_string "$cert")" "$(yaml_string "$key")"
    fi
    printf 'contexts:\n- name: %s\n  context:\n    cluster: %s\n    user: %s\n' \
      "$(yaml_string "$ctx")" "$(yaml_string "$ctx")" "$(yaml_string "$ctx")"
    [ -z "$ns" ] || printf '    namespace: %s\n' "$(yaml_string "$ns")"
  } >"$work/new-$i"
  rm -f "$src" "$work/token-$i"
  list="$list:$work/new-$i"
done
merged="$work/merged"
KUBECONFIG="$list" kubectl config view --raw --flatten >"$merged"
publish "$merged"
