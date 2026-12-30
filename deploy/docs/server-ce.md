# Installing VorPilot Server CE

This installs VorPilot Server CE on one cluster with its published chart
(source in [deploy/chart](https://github.com/vortilis/vorpilot/tree/main/deploy/chart)) and images: a web UI behind your OIDC
sign-in that shows that
cluster, plus any others you add (step 6). Every signed-in user works with the
permissions you give the installation (step 4); Server CE does not act as the
individual user.

## Who it is for

Server CE shows how VorPilot Server works: one web UI for your clusters
behind your company sign-in. It is a demonstration, not a production setup,
because of two limits:

- **No per-user identity.** The sign-in only decides who gets in. Inside,
  everyone works with the same credentials: the installation's ServiceAccount
  or the kubeconfig contexts you add. Kubernetes RBAC and the audit log see that
  one account, not the person.
- **No agents.** Server CE reaches every cluster directly with credentials kept
  in a Secret of its namespace, often long-lived tokens. There are no agent
  tunnels for clusters it cannot reach, and no port forwarding.

A small team could run several installations, each with its own kubeconfig
and allowed groups: one for admins, one for developers, one for QA. We don't
recommend it. It is insecure: every user of an installation holds all its
permissions, the credentials are shared and long-lived, and nothing in the
cluster records who did what. [VorPilot Server](https://github.com/vortilis/se) acts as
each signed-in user with their own groups and connects clusters through agents.

To try it on your machine first, without a cluster or an identity provider of
your own, run the demo in the [quickstart](https://github.com/vortilis/vorpilot/blob/main/QUICKSTART.md).

## Before you start

You need:

- a Kubernetes 1.33+ cluster that can provide a LoadBalancer address, with a
  network plugin that enforces NetworkPolicy: the chart's policies keep other
  pods from calling Scout, and its cluster permissions, directly;
- `kubectl` with cluster-admin permissions and Helm 3.14+;
- a Gateway API controller: Envoy Gateway 1.9 or later (step 1 installs it;
  Envoy Gateway 1.10 runs on Kubernetes 1.34–1.37, 1.9 on 1.33–1.36), or
  [Traefik or another one](https://github.com/vortilis/vorpilot/blob/main/deploy/docs/traefik.md);
- a DNS name for the UI;
- an OIDC client in your identity provider with the redirect URI
  `https://<UI hostname>/oauth2/callback`.

The commands below use these variables. Change the values for your setup:

```bash
export NS=vp-ce                                   # the installation's namespace
export HOST=vorpilot.example.com                  # the UI hostname
export VERSION=<version>                          # the release to install (see the releases page)
export GATEWAY_CLASS=eg                           # the GatewayClass of your Gateway API controller
export GATEWAY_NS=envoy-gateway-system            # the namespace of the Envoy Gateway controller
export ISSUER=letsencrypt                         # the cert-manager ClusterIssuer for the UI certificate
```

If the cluster already runs Envoy Gateway, find its namespace with
`kubectl get deploy -A | grep envoy-gateway`; list the issuers with
`kubectl get clusterissuer`.

The commands run against kubectl's current context: switch it to the
installation's cluster first (`kubectl config use-context <cluster>`), or add
`--context` to `kubectl` and `--kube-context` to `helm`.

## 1. Prerequisites

Skip whatever the cluster already has.

**Gateway API controller.** Server CE publishes its UI only through Gateway API
(`Gateway` and `HTTPRoute`); Ingress isn't supported, because the UI's gRPC-Web
streams need HTTP/2 end to end. If the cluster has no Gateway API controller,
install Envoy Gateway. It brings the Gateway API CRDs and runs next to an
Ingress controller you may already have:

```bash
helm install eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.0 \
  --namespace "$GATEWAY_NS" --create-namespace

kubectl apply -f - <<EOF
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: $GATEWAY_CLASS
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
EOF
```

On Kubernetes 1.33, install `v1.9.4` instead. An Envoy Gateway you already run
works if it is 1.9 or later; 1.7 and older don't know the chart's keepalive
field and drop it, so upgrade first (see [Upgrades](#envoy-gateway)). The chart
sets everything through Envoy Gateway's standard policies; no extension APIs
need turning on.

For another controller, follow [Traefik and other controllers](https://github.com/vortilis/vorpilot/blob/main/deploy/docs/traefik.md):
it sets `gateway.envoyGateway.enabled: false` and the listener port, and says
what to configure in the controller instead. To use a Gateway you already have,
set `gateway.create: false` and `gateway.parentRef`.

**The UI certificate.** With cert-manager, the chart requests the certificate
from a `ClusterIssuer` with a DNS-01 solver: the Gateway listens on HTTPS only,
so an HTTP-01 challenge can't reach it. Without cert-manager, put a certificate
for `$HOST` into a TLS Secret named `vpce-tls` in `$NS` (after step 3 creates
the namespace) and leave `tls.clusterIssuer` out of the values.

## 2. Chart and images

Add the chart repository:

```bash
helm repo add vorpilot https://vortilis.github.io/charts   # "already exists" is fine
helm repo update vorpilot
helm search repo vorpilot/vpce --versions    # the published versions
```

The same chart is in the OCI registry as `oci://ghcr.io/vortilis/charts/vpce`:
use that reference instead of `vorpilot/vpce` in the commands below if you
prefer it or mirror OCI artifacts.

The chart of version X runs the published images of version X,
`ghcr.io/vortilis/vorpilot-scout-ce` and `ghcr.io/vortilis/vorpilot-frontend-ce`,
for `linux/amd64` and `linux/arm64`. Nothing to build. Each release's
[page](https://github.com/vortilis/vorpilot/releases) lists them; `latest`
points at the newest release, but the chart always pins its own version. To
run images from your own registry or your own build, see
[Images from source](#images-from-source).

The images and the OCI chart are signed by this repository's release workflow
(keyless cosign), and the images carry a build attestation as well. To check an
image before you install it:

```bash
cosign verify "ghcr.io/vortilis/vorpilot-scout-ce:$VERSION" \
  --certificate-identity "https://github.com/vortilis/vorpilot/.github/workflows/release.yml@refs/tags/v$VERSION" \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

## 3. Identity provider secret

The OIDC client's secret, from the client's settings in your identity provider.
Run this line alone, then type the secret: it is not shown and stays out of the
shell history.

```bash
read -rs CLIENT_SECRET
```

Then the namespace and the Secret with it and the sign-in cookie's key. They go
through stdin: arguments show in the machine's process list.

```bash
kubectl create namespace "$NS"
kubectl -n "$NS" create secret generic vpce-oidc --from-env-file=/dev/stdin <<EOF
client-secret=${CLIENT_SECRET:?}
cookie-secret=$(openssl rand -base64 32 | tr '+/' '-_')
EOF
unset CLIENT_SECRET
```

The provider can run anywhere, including inside your network, as long as the
installation's pods reach it, users' browsers reach its login page, and its
certificate is trusted. For a certificate from a private CA, add its PEM as
`oidc.caBundle` to the values.

## 4. Install

```bash
cat > vpce-values.yaml <<EOF
gateway:
  hostname: $HOST
  className: $GATEWAY_CLASS
  envoyGateway:
    controllerNamespace: $GATEWAY_NS
tls:
  clusterIssuer: $ISSUER
oidc:
  issuerUrl: https://idp.example.com/
  clientId: vorpilot
  existingSecret: vpce-oidc
  # Only members of these groups get in (the groups claim of the ID token).
  # allowAnyUser: true instead lets in every user the provider signs in.
  allowedGroups: [platform-admins]
scout:
  clusterAccess:
    inCluster:
      # The permissions every signed-in user has on this cluster: view (read-only,
      # no Secrets), edit or admin. Exec into pods and other changes need edit.
      clusterRole: view
EOF

helm install vpce vorpilot/vpce --version "$VERSION" --namespace "$NS" -f vpce-values.yaml
```

`oidc.issuerUrl` is the `issuer` of `curl -s <issuer>/.well-known/openid-configuration`,
character for character: with or without the trailing slash, as there.
`allowedGroups` are matched against the ID token's `groups` claim
(`oidc.groupsClaim` for another name). In a few
minutes `kubectl -n "$NS" get pods` shows every pod ready (`helm install --wait`
waits for that too). With a Vertical Pod
Autoscaler in the cluster, add `vpa.enabled: true`. To run the pods on
particular nodes (a node pool with a taint), set `scheduling` (`nodeSelector`,
`tolerations`, `affinity`, `topologySpreadConstraints`, `priorityClassName`);
each component also takes its own. On GKE, which refuses Service external IPs,
pin the Gateway's address with `gateway.envoyService.loadBalancerIP`, not
`gateway.addresses`.
`helm show values vorpilot/vpce --version "$VERSION"` lists every option and
what it does.

You don't need a kubeconfig for this cluster: the chart gives Scout access to
it through its ServiceAccount. Step 6 adds other clusters. One installation
per namespace: the resource names are fixed. Where something other than the
network plugin isolates the namespace, `networkPolicy.enabled: false` drops
the chart's policies.

## 5. DNS and sign-in

```bash
kubectl -n "$NS" get gateway vpce           # ADDRESS
```

Point `$HOST` at that address. With external-dns watching Gateway routes, the
record appears by itself: check with `dig +short "$HOST"`. The certificate does
not wait for it: a DNS-01 issuer proves the name without the A record.

Wait until `kubectl -n "$NS" get certificate vpce-tls` is Ready. Then
`curl -sI "https://$HOST/"` answers `302` with a `location` at your identity
provider. Open `https://$HOST` and sign in: the UI shows this cluster as
`local`.

## 6. Other clusters

`add-clusters.sh` adds clusters from your kubeconfig. It and
`remove-clusters.sh` are files of each release: take those of the version you
installed.

```bash
for script in add-clusters.sh remove-clusters.sh; do
  curl -fsSLO "https://github.com/vortilis/vorpilot/releases/download/v$VERSION/$script"
done
chmod +x add-clusters.sh remove-clusters.sh
```

Name the contexts to add:

```bash
./add-clusters.sh -n "$NS" prod-eu staging-us
```

Each context shows up in the UI under its own name, next to this cluster, and
everyone who signs in works on it with that context's credentials. The script
keeps them in the Secret `vpce-clusters` and reaches the installation through
your current kubectl context (`--context` names another one).

The first run creates the Secret. Point the installation at it in
`vpce-values.yaml`, next to the `clusterAccess` keys from step 4:

```yaml
scout:
  clusterAccess:
    kubeconfigSecret: vpce-clusters
```

and upgrade:
`helm upgrade vpce vorpilot/vpce --version "$VERSION" --namespace "$NS" -f vpce-values.yaml`.
After that, the script restarts Scout itself whenever it changes the Secret.

A context only works from inside a pod if it has a token or a client
certificate, and a server address the pod can reach. The script refuses local
addresses such as `localhost`, `127.0.0.1` and the `https://0.0.0.0:<port>`
of a cluster that runs in Docker, such as kind: for such a cluster on the installation's Docker
network, add a context with its server container's address and port 6443.
`--service-account` needs a context that is cluster-admin on its cluster
(`kubectl --context prod-gke auth can-i '*' '*' --all-namespaces` says `yes`). It also refuses contexts that sign in through a
plugin, such as `gke-gcloud-auth-plugin`, `aws eks get-token` or `kubelogin`,
because the image has no cloud CLIs. Add those with `--service-account`:

```bash
./add-clusters.sh -n "$NS" --service-account --role view prod-gke
```

This creates on that cluster a namespace `vorpilot-ce`, a ServiceAccount, a
binding to the role you pick and a Secret holding the account's token, and
gives Server CE that token. Everyone who signs in works on that cluster with
the role's permissions:

| `--role` | Permissions |
|---|---|
| `view` (default) | read-only, no Secrets |
| `edit` | also changes, Secrets and exec into pods in every namespace; no RBAC |
| `admin` | also Roles and RoleBindings inside namespaces; no cluster-wide resources (nodes, namespaces, CRDs, ClusterRoles) |
| `cluster-admin` | full control of the cluster |

These four roles are a starting point; you can give the account any permissions
by deploying the bindings yourself. Permissions in Kubernetes add up, so to give
more than `view`, for example `edit` in one namespace only, keep `--role view`
and bind the account there:

```bash
kubectl --context prod-gke -n team-a create rolebinding vorpilot-ce-edit \
  --clusterrole edit --serviceaccount vorpilot-ce:vorpilot-ce
```

To give less than `view`, for example access to a few namespaces only, create
your own ServiceAccount, its bindings and a token, put a context with that
token in your kubeconfig and add it without `--service-account`.

To change the role later, run the same command with another `--role`: the
script keeps the account and its token and rebinds it. The token never expires:
it works until you delete its Secret. Before creating anything, the script
lists what it will create and waits for you to type `yes`. Without a terminal,
pass `--accept-long-lived-token`. To take the access away later:

```bash
kubectl --context prod-gke -n vorpilot-ce delete secret vorpilot-ce-token
```

List the clusters, or remove one:

```bash
./add-clusters.sh -n "$NS" --list
./remove-clusters.sh -n "$NS" staging-us
```

Removing a cluster only takes it out of Server CE. A ServiceAccount the script
created stays on that cluster until you delete it:

```bash
kubectl --context prod-gke delete clusterrolebinding vorpilot-ce:vorpilot-ce
kubectl --context prod-gke delete namespace vorpilot-ce
```

## 7. Chart sources

The Helm releases pages show newer versions of each release's chart and
upgrade to them, from the chart repositories and registries you list.
Without a list, Server CE makes no outbound request for charts at all: the
pages work, without updates. List the sources in `vpce-values.yaml`:

```yaml
scout:
  helmSources:
    - {name: jetstack, kind: http, url: https://charts.jetstack.io}
    - {name: bitnami, kind: oci, url: oci://registry-1.docker.io/bitnamicharts}
    - {name: internal, kind: http, url: http://charts.charts.svc:8080, allowInternal: true}
    - {name: private, kind: http, url: https://charts.example.com, credentialsSecret: charts-example-creds}
```

and upgrade as above. The chart passes the list to Scout as the environment
variable `SCOUT_HELM_SOURCES` (JSON); a list that does not parse, or names a
field Scout does not know, turns chart sources off and says so in Scout's log.

- `kind`: `http` for a repository with an `index.yaml`, `oci` for a registry.
- Scout reads indexes and tags only from the hosts listed. Chart archives may
  also come from public hosts a repository points to (GitHub releases, a CDN).
- No request reaches an internal address (private networks, loopback)
  unless the source sets `allowInternal`, for a repository inside your
  network. The cloud's metadata service stays out of reach even then.
- A private source names a Secret in the installation's namespace with the
  keys `username` and `password` (a token goes in `password`). The chart lets
  Scout read exactly the Secrets the list names, nothing else of the
  namespace. Scout reads them again after `SCOUT_HELM_CREDENTIALS_TTL` (one
  minute by default), and a source that failed is asked again after
  `SCOUT_HELM_SOURCE_ERROR_TTL`: a corrected password can take up to both to
  show. Credentials never go in the URL: a list with one is refused, and a
  redirect from `https` to `http` is not followed.

```bash
kubectl -n "$NS" create secret generic charts-example-creds \
  --from-literal=username=robot --from-literal=password='<token>'
```

"Install chart" searches the sources for a chart to install as a new release.
It can also search [Artifact Hub](https://artifacthub.io), the public chart
catalog, and install a chart it lists from the repository the catalog names:

```yaml
scout:
  artifactHub:
    enabled: true
```

The chart passes it to Scout as `SCOUT_HELM_ARTIFACT_HUB`. Off by default:
Scout then makes no request to the catalog. On, it reaches the catalog and
the repositories it names at public addresses only, never an internal one,
and never with credentials. In a closed network leave it off.

The limits of chart traffic and Helm operations have defaults that suit most
installations. To change one, set it under `scout.env` in `vpce-values.yaml`
(for example `SCOUT_HELM_SOURCE_TIMEOUT: 1m`) and upgrade:

| Variable | Default | What it bounds |
|---|---|---|
| `SCOUT_HELM_OPERATION_TIMEOUT` | `5m` | one rollback, upgrade, uninstall or install, waiting for the resources included (Helm's `--timeout`). It also sets how long a release left in `pending-*` or `uninstalling` counts as busy: this timeout plus a minute after the operation started, or three timeouts after its latest hook started. Until then the release page shows the operation as running, and rollback, uninstall and API mapping are refused. After that the release counts as stuck and can be rolled back. An operation started elsewhere with a longer timeout (`helm --timeout`, a GitOps controller) can still be running at that point. |
| `SCOUT_HELM_SOURCE_TIMEOUT` | `30s` | one request to a chart repository, registry or Artifact Hub |
| `SCOUT_HELM_INDEX_TTL` | `10m` | how long a repository's index or a registry's tag list is kept before it is read again |
| `SCOUT_HELM_SOURCE_ERROR_TTL` | `1m` | how long a source that did not answer is left alone before it is asked again |
| `SCOUT_HELM_INDEX_CACHE_MIB` | `64` | the kept indexes and tag lists together, in MiB |
| `SCOUT_HELM_MAX_INDEX_MIB` | `32` | the largest index (or Artifact Hub answer) read, in MiB |
| `SCOUT_HELM_MAX_CHART_MIB` | `16` | the largest chart archive downloaded, in MiB |
| `SCOUT_HELM_SOURCE_CONCURRENCY` | `4` | the chart lookups one request runs at once, the chart details read at once, and the previews that fetch charts run at once |
| `SCOUT_HELM_MAX_REDIRECTS` | `5` | the redirects one chart request follows |
| `SCOUT_HELM_CREDENTIALS_TTL` | `1m` | how long a source's credentials are kept before its Secret is read again |

## 8. Debug containers

**Debug** on a pod adds an ephemeral container with your tools to it and opens
a terminal there. It ends by itself after the time chosen in the dialog, 8
hours at most.

The account Server CE works with on the cluster needs a permission that the
built-in `edit` and `admin` roles do not include; `cluster-admin` does. To add
it to an account with `edit`:

```yaml
# debug-containers.yaml
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: vorpilot-debug-containers
rules:
  - {apiGroups: [""], resources: [pods/ephemeralcontainers], verbs: [patch]}
```

```bash
kubectl --context prod-gke apply -f debug-containers.yaml
kubectl --context prod-gke -n team-a create rolebinding vorpilot-debug-containers \
  --clusterrole vorpilot-debug-containers --serviceaccount vorpilot-ce:vorpilot-ce
```

For the cluster Server CE itself runs in, the account is `scout` in the
installation's namespace. Whoever has this permission can run any image inside
the pods of that namespace, as root unless the namespace's Pod Security level
forbids it, and read the files of their applications. In Server CE that is
every signed-in user.

The dialog offers the image `busybox:1.37`. Where the nodes cannot pull from
Docker Hub, name an image of your registry in `vpce-values.yaml` and upgrade;
it must have `/bin/sh` and `sleep`:

```yaml
scout:
  env:
    SCOUT_DEBUG_IMAGE: registry.example.com/tools/busybox:1.37
```

## Upgrades

Upgrade with the values file you installed with, to the chart of the new
version, which runs the images of that version:

```bash
helm repo update vorpilot
helm upgrade vpce vorpilot/vpce --version <new version> --namespace "$NS" -f vpce-values.yaml
```

Use the values file or `--reset-then-reuse-values`: plain `--reuse-values` also
keeps the previous chart's defaults, so changed ones, such as pinned images with
their security updates, are not applied.

Each release's notes (on the [releases page](https://github.com/vortilis/vorpilot/releases))
say what to do first, if anything. Take that release's `add-clusters.sh` and
`remove-clusters.sh` too.

A release with `--reuse-values` from a chart before Envoy Gateway's own
keepalive field stops with `clientKeepalive.timeout (30s) must be below its
interval`: the values file or `--reset-then-reuse-values` takes the new
default, 29s.

### Envoy Gateway

The chart needs Envoy Gateway 1.9 or later. To move one you installed with
step 1 to 1.10, apply its CRDs first, then upgrade the controller: `helm
upgrade` never updates a chart's CRDs. `--reset-then-reuse-values` keeps your
settings but takes the new chart's images; plain `--reuse-values` would keep
running the old controller image.

```bash
helm pull oci://docker.io/envoyproxy/gateway-helm --version v1.10.0 --untar --untardir eg-v1.10.0
kubectl apply --server-side --force-conflicts -f eg-v1.10.0/gateway-helm/charts/crds/crds/gatewayapi-crds.yaml
kubectl apply --server-side --force-conflicts -f eg-v1.10.0/gateway-helm/charts/crds/crds/generated
helm upgrade eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.0 \
  --namespace "$GATEWAY_NS" --reset-then-reuse-values
kubectl -n "$GATEWAY_NS" rollout status deploy/envoy-gateway
kubectl -n "$NS" get gateway,httproute,clienttrafficpolicy   # Programmed / Accepted
```

The order against a VorPilot upgrade does not matter: this chart works with
both 1.9 and 1.10. Earlier instructions turned on
`config.envoyGateway.extensionApis.enableEnvoyPatchPolicy`; the chart no longer
uses it, and it can stay or go.

## Images from source

To run images you built — from a modified tree, or pushed to a registry of
your own — build them from a clone of this repository and push them:

```bash
export REGISTRY=registry.example.com/team/        # where the images go, with the trailing slash
make images IMAGE_PREFIX="$REGISTRY"
docker push "${REGISTRY}vorpilot-scout-ce:$(make -s version)"
docker push "${REGISTRY}vorpilot-frontend-ce:$(make -s version)"
```

The images are built for the platform of your Docker engine. For a cluster on
another one, prefix `make images` with `DOCKER_DEFAULT_PLATFORM=linux/amd64` (or
`linux/arm64`). Point the values at them:

```yaml
scout:
  image:
    repository: registry.example.com/team/vorpilot-scout-ce
    tag: "<version>"
frontend:
  image:
    repository: registry.example.com/team/vorpilot-frontend-ce
    tag: "<version>"
```

When the registry needs credentials to pull, create a pull Secret in the
installation's namespace and name it in `vpce-values.yaml`: every pod of the
chart pulls with it, the Envoy Gateway proxy included.

```bash
kubectl -n "$NS" create secret docker-registry registry-key \
  --docker-server=<registry host> --docker-username=<user> --docker-password='<token>'
```

```yaml
imagePullSecrets: [registry-key]
```

The chart in `deploy/chart` installs the same way from the clone:
`helm install vpce deploy/chart …`.

## Removal

To remove the installation:

```bash
helm uninstall vpce --namespace "$NS"
```

The clusters Secret and the Secrets with the credentials of your chart sources
are not part of the chart. Delete them yourself, the clusters Secret with
`kubectl -n "$NS" delete secret vpce-clusters`.

