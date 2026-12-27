# VorPilot Server SE

Server SE is the edition of VorPilot Server for teams in production. It runs the
same web UI as [Server CE](https://github.com/vortilis/vorpilot/blob/main/deploy/docs/server-ce.md), built on the code of this repository,
and adds what a team needs to give many people access to many clusters safely.
Its charts and images are published by VorPilot; the edition is used under the
[Server SE EULA](https://vortilis.com/eula/). It is in beta and free until February 28, 2028;
the beta may be extended. Up to 10 people at a time need no license key, more people a
free one: no account, no registration (see [License](#7-license)). Its charts call it
Server Standard (online license) and Server Pro (air-gapped license): the
software is the same.

## What it adds to Server CE

| | Server CE | Server SE |
|---|---|---|
| Sign-in | OIDC | OIDC |
| Who Kubernetes sees | the installation's account, the same for everyone | each signed-in user, with their groups |
| Permissions | one set for everyone | Kubernetes RBAC of each user and group, per cluster and per namespace |
| Users with access to only some namespaces | – | ✓ |
| Who sees which cluster | everyone who signs in | by group, set by the hub's admins |
| How clusters connect | the hub holds a kubeconfig for each | an agent in each cluster connects out to the hub |
| Port forwarding | – | ✓, through the hub to the user's computer |
| kubectl or desktop clients | – | through the hub, one kubeconfig for every cluster the user sees |
| Admins area | – | ✓ |
| Replicas | one | several, no single point of failure |

In more detail:

- **Agents.** Every cluster, the hub's own included, runs a small agent that
  connects out to the hub over TCP 443. Nothing in the cluster is opened to the
  internet, the hub needs no route to it and keeps no long-lived credentials
  for it. An admin creates the install command in the UI ("Connect a cluster");
  one `helm install` on the cluster connects it.
- **Per-user identity.** The hub acts on every cluster as the signed-in user
  with their groups (impersonation, with a prefix: group `team-a` is
  `vorpilot:team-a` on the clusters). The RoleBindings decide what each person
  sees and changes, and the cluster's audit log names the person.
- **Port forwarding.** A port forward opened in the browser runs on the hub and
  arrives on the user's computer through `vorpf`, a small helper application for
  macOS, Windows and Linux, with the user's own permissions.
- **kubectl through the hub.** In Settings → kubectl access a user downloads one
  kubeconfig with every cluster they see, or runs a one-line setup that adds
  them to their own kubeconfig after approval in the browser. kubectl and
  desktop clients such as Lens or k9s then reach those clusters through the hub,
  with the same permissions as in the UI. Personal tokens with a lease, revocable
  by the user and by admins.
- **Cluster visibility.** Admins decide which groups see which cluster, and who
  may use kubectl on it.
- **Users' groups from your own source**, optionally: a `UserGroups` object per
  user, written by your job from LDAP or an HR system, sets the user's groups in
  the whole hub and can decide who may sign in.
- **Admins area**: cluster agents, cluster visibility, kubectl access, the users
  working now, sign-in, chart sources for the Helm pages, the hub's settings,
  the license.
- **Scales out**: Scout runs in several replicas with a leader, the proxies, the
  sign-in and the UI in two each, spread over nodes.
- **Monitoring**: Prometheus metrics, an optional PodMonitor and alert rules, an
  access log with a keyed hash of the user.

## Before you start

You need:

- a Kubernetes 1.33+ cluster for the hub that can provide LoadBalancer
  addresses, with a network plugin that enforces NetworkPolicy;
- `kubectl` with cluster-admin permissions and Helm 3.14+;
- a Gateway API controller: Envoy Gateway 1.9 or later (step 1 installs it;
  Envoy Gateway 1.10 runs on Kubernetes 1.34–1.37, 1.9 on 1.33–1.36), or
  [Traefik or another one](https://github.com/vortilis/vorpilot/blob/main/deploy/docs/traefik.md);
- three DNS names: the UI, and for the agents a control and a tunnel endpoint;
- an OIDC client in your identity provider (Keycloak, Dex, Authentik, Okta,
  Microsoft Entra ID, Google or any other OIDC provider) with the redirect URI
  `https://<UI hostname>/oauth2/callback`, whose ID token carries the user's
  email and groups;
- the identity provider's group of VorPilot admins (there is no default);
- for a license key, outbound HTTPS from the hub to `api.vortilis.com`. Without a
  key, or with an air-gapped license, the hub does not contact it.

Clusters you connect need Kubernetes 1.27+ and outbound TCP 443 to the hub's
agent endpoints.

```bash
export NS=vorpilot                                # the hub's namespace
export HOST=vorpilot.example.com                  # the UI hostname
export AGENTS=agents.vorpilot.example.com         # the agents' control endpoint
export TUNNEL=tunnel.vorpilot.example.com         # the agents' tunnel endpoint
export VERSION=<version>                          # the release to install
export ADMINS=platform-admins,sre                 # your IdP groups of VorPilot admins, comma-separated
export EG_NS=envoy-gateway-system                 # the namespace of the Envoy Gateway controller
export ISSUER=letsencrypt                         # your cert-manager ClusterIssuer
```

If the cluster already runs Envoy Gateway, find its namespace with
`kubectl get deploy -A | grep envoy-gateway`; list the issuers with
`kubectl get clusterissuer`.

The commands of steps 1–6 run against kubectl's current context: switch it to
the hub's cluster first (`kubectl config use-context <hub>`), or add
`--context` to `kubectl` and `--kube-context` to `helm`.

## 1. Prerequisites

Skip whatever the cluster already has.

**Envoy Gateway** (for Traefik or another Gateway API controller, follow
[Traefik and other controllers](https://github.com/vortilis/vorpilot/blob/main/deploy/docs/traefik.md) instead):

```bash
helm install eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.0 \
  --namespace "$EG_NS" --create-namespace

kubectl apply -f - <<'EOF'
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: eg
spec:
  controllerName: gateway.envoyproxy.io/gatewayclass-controller
EOF
```

On Kubernetes 1.33, install `v1.9.4` instead. An Envoy Gateway you already run
works if it is 1.9 or later. With 1.7 or older the chart stops at the agent
routes (their CRDs serve no TLSRoute v1), and the keepalive field would be
dropped, so upgrade first (see [Upgrades](#envoy-gateway)). The chart sets
everything through Envoy Gateway's standard policies; no extension APIs need
turning on.

**cert-manager** with a `ClusterIssuer` that can issue a certificate for
`$HOST` with a DNS-01 solver (the Gateway listens on HTTPS only), named
`$ISSUER`. Without cert-manager, bring your own TLS Secret and set
`certificate.create: false`. The agent endpoints need no public certificate:
the hub serves its own.

The UI certificate must be trusted by the users' operating systems, not only
by their browsers: port forwarding goes through `vorpf`, which checks it
against the system's trust store and has no "proceed anyway". With a
certificate from a private CA, install that CA as trusted on the users'
computers (step 12, "For the users", says how).

```bash
helm install cert-manager oci://quay.io/jetstack/charts/cert-manager --version v1.20.1 \
  --namespace cert-manager --create-namespace --set crds.enabled=true
```

**The Vertical Pod Autoscaler**, optional: without it, add
`--set vpa.enabled=false --set scout.autoscaling.mode=none` to the install.

## 2. Charts

The charts are in the Helm repository and in the OCI registry, both signed:

```bash
helm repo add vorpilot https://vortilis.github.io/charts   # "already exists" is fine
helm repo update vorpilot
helm search repo vorpilot/vorpilot-server --versions
```

| Chart | Where it goes |
|---|---|
| `vorpilot-server` | the hub |
| `vorpilot-agent` | each cluster; the UI writes its command (step 8) |
| `vorpilot-rbac-bootstrap` | Kubernetes RBAC for VorPilot on a cluster, optional (steps 9 and 11) |
| `vorpilot-crds` | the hub's CRDs, once per cluster that runs several hubs ([Several hubs in one cluster](#several-hubs-in-one-cluster)) |

`oci://ghcr.io/vortilis/charts/<chart>` works instead of `vorpilot/<chart>`.
Chart version X runs the images of version X, `ghcr.io/vortilis/vorpilot-scout`
and `ghcr.io/vortilis/vorpilot-frontend`, for `linux/amd64` and `linux/arm64`.

## 3. Secrets

```bash
kubectl create namespace "$NS"

# The OIDC client's secret (from the client's settings in your identity
# provider), and the sign-in cookie's key. read -s keeps the secret off the
# screen and out of the shell history.
read -rs CLIENT_SECRET
kubectl -n "$NS" create secret generic vorpilot-oidc \
  --from-literal=client-secret="$CLIENT_SECRET" \
  --from-literal=cookie-secret="$(openssl rand -base64 32 | tr '+/' '-_')"
unset CLIENT_SECRET

# The kubeconfig of direct clusters (step 11): empty while every cluster
# connects through an agent.
printf 'apiVersion: v1\nkind: Config\nclusters: []\ncontexts: []\nusers: []\n' | gzip -c > kubeconfig.gz
kubectl -n "$NS" create secret generic scout-kubeconfig --from-file=kubeconfig.gz=kubeconfig.gz
```

## 4. Install the hub

```bash
cat > vorpilot-values.yaml <<EOF
namespace: $NS
gateway:
  className: eg
  hostname: $HOST
  controllerNamespace: $EG_NS
clusterIssuerName: $ISSUER
certificate:
  dnsNames: [$HOST]
idp:
  provider: oidc          # any OIDC provider, Dex, Keycloak and Authentik included
  oidc:
    # issuer, authorization_endpoint, token_endpoint and jwks_uri from
    # curl -s <issuer>/.well-known/openid-configuration, character for
    # character (issuerUrl with or without the trailing slash, as there).
    # The ID token's claims "email" and "groups" are read; other names go in
    # emailClaim and groupsClaim here.
    issuerUrl: https://idp.example.com/
    loginUrl: https://idp.example.com/authorize
    redeemUrl: https://idp.example.com/token
    jwksUrl: https://idp.example.com/keys
    clientId: vorpilot
oauth2Proxy:
  existingSecret: vorpilot-oidc
  config:
    redirectUrl: https://$HOST/oauth2/callback
    # allowedGroups: "developers,qa,$ADMINS"   # only these groups get in
scout:
  config:
    adminGroups: "$ADMINS"   # VorPilot admins, comma-separated: required, no default
agents:
  enabled: true
  crd:
    create: true
  registry:
    createNamespace: true
  gateway:
    ingress:
      enabled: true
      controlHostname: $AGENTS
      tunnelHostname: $TUNNEL
      mode: gateway        # a Gateway with TLS passthrough; or loadBalancer
EOF

helm install vorpilot vorpilot/vorpilot-server --version "$VERSION" \
  --namespace "$NS" -f vorpilot-values.yaml
```

In a few minutes `kubectl -n "$NS" get pods` shows every pod ready.

`helm show values vorpilot/vorpilot-server --version "$VERSION"` lists every
option with what it does; the chart checks them and stops with a message if
something is missing or inconsistent.

- If users open the hub on a port other than 443, put it in
  `oauth2Proxy.config.redirectUrl`: port forwards go to the same port.
- `gateway.controllerNamespace` is the namespace of the Envoy Gateway
  controller: the controller runs the hub's Gateway proxies there, and the
  chart puts their VerticalPodAutoscalers next to them.
- `idp.provider: dex`, `keycloak` or `authentik` instead of `oidc` take the same
  URLs plus the provider's in-cluster address, so the hub redeems tokens and
  reads keys inside the cluster; see their blocks in `helm show values`.
- The agents' registry lives in its own namespace, `vorp-agent-registry` unless
  you set `agents.registry.namespace`. It serves one hub: a second hub in the
  same cluster needs a namespace of its own
  ([Several hubs in one cluster](#several-hubs-in-one-cluster)). It is kept on
  uninstall (see Removal).
- Port forwards have three limits under `scout.portForward.limits`:

  | Key | Default | What it limits |
  |---|---|---|
  | `maxRemoteSessions` | 256 | Port forwards open through the hub, all users together. |
  | `maxSessionsPerOwner` | 16 | Port forwards one user keeps open; at most `maxRemoteSessions`. |
  | `maxConnectionsPerSession` | 32 | TCP connections one port forward carries at once, 1–1024. |

  Each connection costs the port-forward service up to 1 MiB of buffered data
  and its own stream to the cluster's API server (or the agent's tunnel), so
  raise `maxConnectionsPerSession` for clients that keep many connections open,
  such as a database connection pool, not for short bursts: `vorpf` holds a
  connection over the limit until one closes. Changing any of the three restarts
  Scout and `scout-pf` and ends the port forwards that are open.

The agents reach the hub on their two hostnames, both on port 443, with TLS
passed through to the hub untouched. `mode: gateway` needs a controller with
`TLSRoute` v1 (Gateway API 1.5 or later) and TLS passthrough (Envoy Gateway
1.9+ and Traefik 3.7+ have both); otherwise use
`mode: loadBalancer`, two LoadBalancer Services straight to the hub. Restrict
who may reach them to your clusters' egress addresses where you can
(`agents.gateway.ingress.loadBalancer.loadBalancerSourceRanges`).

## 5. DNS

```bash
kubectl -n "$NS" get gateway vorp-gateway         # the UI: point $HOST at its ADDRESS
kubectl -n "$NS" get gateway vorp-agent-gateway   # the agents: point $AGENTS and $TUNNEL at its ADDRESS
```

With `mode: loadBalancer`, point `$AGENTS` at `svc/vorp-agent-control` and
`$TUNNEL` at `svc/vorp-agent-tunnel` instead.

With external-dns watching Gateway routes, the records appear by themselves:
check with `dig +short "$HOST"`. The certificate does not wait for them: a
DNS-01 issuer proves the name without the A record.

The agent endpoints answer with the hub's own certificate:
`openssl s_client -connect "$AGENTS:443" -servername "$AGENTS" </dev/null | grep subject`
shows `CN=scout-agent-gateway`.

## 6. Sign in

Wait until `kubectl -n "$NS" get certificate vorp-tls` is Ready. Then
`curl -sI "https://$HOST/"` answers `302` with a `location` at your identity
provider. Open `https://$HOST` and sign in: members of `$ADMINS` sign in as
admins.

## 7. License

The hub works without a license: every feature, for up to 10 people at a time.
Nothing about it is sent to us, and there is nothing to do in this step.

**The beta.** Server SE is in beta and free until February 28, 2028. The beta may be
extended. If the terms change, we'll announce it well in advance. A hub without a key
keeps working with every feature, for up to 10 people at a time.

**More people.** A key for up to 99 people at a time is free too: in
**Admins area → License** choose **Get a free key**. The hub
sends us its ID and the version of the [EULA](https://vortilis.com/eula/) you
accept with it, and nothing else: no email address, no account. After that it
confirms the key with us when it starts and about every two days, and more often
once the key has ended or while it is not confirmed; it sends the key and its ID.
The key belongs to this hub and is valid until the end of the beta. We remove the
free key of a hub that has not contacted us for 90 days; it can get one again the
same way.

A new hub, for example after rebuilding the cluster, gets a key of its own the same
way; there is nothing to free on the old one.

**Who counts.** A person holds one seat, whatever they use: the web UI, a port
forward or `kubectl` through the hub. The seat is free a few minutes after the
last use (`scout.config.sessionTTL`, 15 minutes by default). A `kubectl` lease
that an admin or a `UserGroups` object renews takes no seat: using `kubectl`
does. **Admins area → Users** shows who holds one and with what.

**When every seat is taken**, the next person is told so and waits: VorPilot
opens by itself once a seat is free. While more people work than there are
seats, for example after a license ended, nobody's `kubectl` access is renewed.
An admin can still sign in, to free a seat or to change the license. Freeing a
seat ends that person's web session, port forwards and `kubectl` access; they can
come back after 5 minutes if there is a seat.

**Without a license** a `kubectl` lease lasts at most 72 hours, whatever the
setting in **Admins area → kubectl access** says.

**When a license ends**, its seats stay for 14 days, then the hub goes on as one
without a license. In those days the key can be entered again only on the same
hub, for example after a reinstall. Admins see a warning from 14 days before the
end. The hub checks a key with `api.vortilis.com` and keeps its seats for 14 days
without contact. Nobody is signed out when the limit goes down.

For a hub without internet access that needs more than 10 people there is an
air-gapped license: a file issued for the hub's ID shown on the License tab,
entered with **Activate license**. Ask support@vortilis.com for one.

Server SE is built on the open-source code of this repository. You can ask
support@vortilis.com for access to the rest of its source, for example for a
security review, under an NDA.

## 8. Connect clusters

Connect every cluster through an agent, the hub's own cluster too.

1. As an admin, choose **Connect a cluster** in the cluster switcher (or
   **Admins area → Cluster agents**) and name the cluster.
2. Decide about **Bind the hub's groups on this cluster** (see
   [Permissions](#9-permissions-on-the-clusters)): off, the cluster's own RBAC
   decides; on, the hub's admin groups get `cluster-admin` there.
3. Run the `helm install` command it shows against that cluster, with a
   cluster-admin context. The token in it is shown once.

The cluster appears in **Cluster agents** as Pending, then Active and Healthy,
and in the cluster list for everyone its visibility allows: admins only, until
an admin opens it or sets the default access for all clusters (step 10). The
agent connects
out only and verifies the hub; the hub verifies the agent's certificate, which
the agent renews by itself. Its namespace is `vorp-agent`.

### Connect clusters from CI

A pipeline can connect clusters without the UI. It makes a random token,
hands it to the hub as a Secret in the hub's registry namespace, and installs
the agent with the same token. The hub keeps the token's hash until it expires
and deletes the Secret, so nothing piles up.

1. Turn it on in the hub's values, naming the identity the pipeline has on the
   **hub's** cluster:

   ```yaml
   agents:
     gateway:
       enrollment:
         requests:
           enabled: true
           subjects:
           - {kind: ServiceAccount, name: ci, namespace: ci}
           # or {kind: User, name: ...}, {kind: Group, name: ...}
   ```

2. **Admins area → Cluster agents → Connect clusters from CI** then shows the
   pipeline's two commands with your hub's addresses, certificate and versions
   filled in. The first one, with `HUB_CONTEXT` the kubectl context of the
   hub's cluster, is:

   ```bash
   TOKEN=$(openssl rand -hex 32)
   kubectl --context "${HUB_CONTEXT:?}" create -f - <<EOF
   apiVersion: v1
   kind: Secret
   metadata:
     generateName: enroll-
     namespace: vorp-agent-registry
     labels:
       agents.vortilis.com/enrollment-request: "true"
     annotations:
       agents.vortilis.com/ttl: 1h
       agents.vortilis.com/installations: "1"
   stringData:
     token: "${TOKEN:?}"
   EOF
   ```

   The second one installs the agent on the new cluster with the same token. On
   a cluster that already has the agent it restarts the agent and replaces the
   release's values, group bindings included.

| Part of the Secret | Rule |
|---|---|
| Name | starts with `enroll-` |
| `token` | 32 to 256 characters, random, the only key; not starting with `v1.` |
| `agents.vortilis.com/ttl` | one number with `s`, `m` or `h`, from `1m` to `agents.gateway.enrollment.tokenMaxTtl`; `1h` when absent; counted from the Secret's creation |
| `agents.vortilis.com/installations` | how many clusters the token may register, up to `tokenMaxInstallations`; `1` when absent |

The Secret is of type `Opaque`, without finalizers. A request that breaks a rule
is refused by `kubectl create` with the reason. The hub checks it once more,
without the spaces and line ends around the token, and deletes what it cannot
accept; that reason is in the log of `scout-tunnel-gateway`. Make a new token for
every request: a repeated one keeps its first expiry and limit. The agent may be
installed before the hub has read the token; it tries again by itself.

- **Whoever may create these requests connects clusters to the hub.** The
  listed identities get `create` on Secrets in the registry namespace and can
  read nothing there. A `ValidatingAdmissionPolicy` of the chart limits them to
  requests, because that namespace also holds the agents' credentials. Whoever
  installs the chart needs the permission to create such a policy; if the
  upgrade fails on it, roll the release back, or the identities keep `create`
  on Secrets there without the limit.
  With a default access for a group (step 10), a cluster they connect shows up
  for that group at once, with no admin in between.
- With `subjects` empty, only someone who may already create Secrets in that
  namespace can make a request, such as a cluster admin.
- The token is listed in **Cluster agents** as "enrollment request enroll-…"
  and can be revoked there. The hub logs each accepted and refused request, and
  the token's ID with each agent it registers (`log_type` `AUTH`), never the
  token.
- A tool that keeps the Secret in place, such as Argo CD, creates it again each
  time the hub deletes it: make the request from the pipeline, not from Git.
- The hub's CA in the second command is public and valid for 10 years: keep it
  in the pipeline as a plain variable. Its key is in the Secret `scout-agent-ca`
  of the hub's namespace. **Do not lose that Secret**: with a new CA the agents
  already installed no longer trust the hub, and the pipeline's variable is
  wrong. The connected clusters themselves are recorded in the registry
  namespace (`vorp-agent-registry`): a hub rebuilt without it knows none of
  them, whatever its CA, and each has to be connected again.

## 9. Permissions on the clusters

The hub asks each cluster to act as the signed-in user, with the user's groups
from the identity provider, each with the hub's prefix (`vorpilot:` by
default, one prefix for every cluster). The cluster's RBAC then decides. Out of
the box no group has any permission: someone who belongs to nothing bound gets
`Forbidden` on that cluster, admins included. Nothing is bound for you, because
group names and permission schemes differ from one organization to the next.

### Your clusters already have RBAC for the identity provider's groups

Say the clusters' API servers already accept the same identity provider, with
`--oidc-groups-prefix=oidc:`, and RoleBindings name groups such as
`oidc:team-a` and `oidc:sre`. To give people exactly those permissions through
VorPilot, make the hub send the groups with the same prefix:

```yaml
# vorpilot-values.yaml
scout:
  config:
    impersonateGroupPrefix: "oidc:"   # group sre reaches the clusters as oidc:sre
    adminGroups: "sre"                # who is an admin in VorPilot itself
```

and connect the clusters with **Bind the hub's groups on this cluster** off:
the agents add no bindings and your RBAC applies as it is. The groups the hub
receives must be the identity provider's own names, the same ones the API
servers see.

### Bind groups for VorPilot

On clusters without such RBAC, bind the groups yourself, with the prefix:

```bash
kubectl create clusterrolebinding vorpilot-sre --clusterrole=cluster-admin --group=vorpilot:sre
kubectl create rolebinding team-a-edit -n team-a --clusterrole=edit --group=vorpilot:team-a
```

or keep the set in a values file and install it with `vorpilot-rbac-bootstrap`,
the chart of Kubernetes RBAC for VorPilot. On an agent cluster it installs only
the bindings (`serviceAccount.create: false`):

```yaml
# rbac-prod.yaml
serviceAccount:
  create: false               # the agent has its own; direct clusters leave this out
impersonatedGroups:
  groupPrefix: "vorpilot:"    # the hub's scout.config.impersonateGroupPrefix
  adminGroups: [sre]          # → cluster-admin
  viewerGroups: [developers]  # → view, and read access to nodes
  clusterBindings:            # group → ClusterRole
    - {group: auditors, clusterRole: view}
  namespaceBindings:          # group → ClusterRole in one namespace
    - {group: team-a, namespace: team-a, role: admin}
    - {group: team-b, namespace: team-b, role: edit, createNamespace: true}
  capabilities:               # group → a ClusterRole of its own
    - group: oncall
      name: vorpilot-pod-exec
      rules:
        - {apiGroups: [""], resources: [pods], verbs: [get, list, watch]}
        - {apiGroups: [""], resources: [pods/exec], verbs: [get, create]}
        # Debug containers: neither edit nor admin includes this one.
        - {apiGroups: [""], resources: [pods/ephemeralcontainers], verbs: [patch]}
```

A terminal and port-forward need `get` and `create` on their subresource
(`pods/exec`, `pods/portforward`): the API server authorizes the WebSocket
upgrade they open first with `get`. With `create` alone it refuses that upgrade,
and each terminal or port-forward falls back to SPDY after a refused round.

```bash
helm upgrade --install vorpilot-rbac-bootstrap vorpilot/vorpilot-rbac-bootstrap --version "$VERSION" \
  --namespace kube-system --kube-context prod -f rbac-prod.yaml
```

- A list replaces the chart's (empty) default as a whole. Run the same command
  with a changed file to change the bindings.
- One source of these bindings per cluster: with this release, connect the
  cluster with **Bind the hub's groups** off (their names are the same).
- Users bound in only some namespaces work in those namespaces; the namespace
  selector lists them.
- Prefer exec per namespace: whoever may exec into a pod acts with its
  ServiceAccount, and the node debug pod VorPilot deploys runs as
  `cluster-admin`.
- `pods/ephemeralcontainers` lets a group run any image inside a pod, as root
  unless the namespace's Pod Security level forbids it, and read the files of
  its applications. Leave it out if the group should not have that.
- The Debug dialog offers the image `busybox:1.37`. If the clusters cannot
  pull from Docker Hub, name an image of your registry, with `/bin/sh` and
  `sleep` in it, in the hub's values:
  `scout.extraEnv: [{name: SCOUT_DEBUG_IMAGE, value: registry.example.com/tools/busybox:1.37}]`.

**Bind the hub's groups on this cluster** in "Connect a cluster" is the short
form for the simplest case: the hub's admin groups (`scout.config.adminGroups`)
get `cluster-admin` and its viewer groups (`scout.config.viewerGroups`, none by
default) get `view`. Check first that the cluster has no group of its own with
those prefixed names.

## 10. The Admins area

- **Cluster visibility**: which groups see each cluster, and who may use kubectl
  on it. **Default access** on top of the page is the rule of every cluster
  without one of its own, connected now or later; the dialog lists what it
  opens and closes before you save it. Until you set one, admins alone see the
  clusters with an agent and every signed-in user sees the direct ones (step
  11); kubectl is for admins only. Removing a cluster with an agent removes its
  rules: connected again, it gets the default access. The rules of a direct
  cluster that is gone stay, in case it comes back, in a row marked Orphan;
  Reset removes them.
- **Cluster agents**: the connected clusters, their enrollment tokens, renaming,
  revoking.
- **kubectl access**: the users' tokens and leases, and how a lease is renewed.
- **Users**: who holds a seat now and with what, freeing a seat,
  [blocking a user](#blocking-a-user).
- **Sign-in**: with users' groups from your own source, who may sign in.
- **Chart sources**: the Helm repositories and registries of the Helm pages.

### Blocking a user

**Block user** ends the person's web session, terminals, port forwards and
`kubectl` access through the hub at once. They cannot come back until an admin
unblocks them on the same page; a restart or an upgrade of the hub changes
nothing. A block is the hub's alone: to remove someone for good, also disable
them in your identity provider.

You cannot block yourself. If a blocked admin was the last one, unblock them
with `kubectl` on the hub's cluster. Write the name in lower case; the command
needs `jq` 1.6 or later:

```bash
kubectl -n "$NS" get secret scout-cluster-visibility -o json \
  | jq '.data["policies.json"] |= (@base64d | fromjson | del(.access.blocked["admin@example.com"]) | tojson | @base64)' \
  | kubectl -n "$NS" replace -f -
```

Do not delete this Secret: it also holds the rules of Cluster visibility and
`kubectl`, and without it every blocked user gets back in.

## 11. Direct clusters, if an agent is not an option

A direct cluster is one the hub reaches over the network with a ServiceAccount
token kept in the hub's Secret `scout-kubeconfig`. It is the less safe way: the
token does not expire, it sits on the hub, and the hub needs a route to the
cluster's API server. Use it only where an agent cannot run (see
[Security](#security-what-the-hub-can-do-on-your-clusters)).

`add-direct-clusters.sh`, a file of each Server release, does it for contexts
of your kubeconfig: it installs `vorpilot-rbac-bootstrap` on each cluster (the
ServiceAccount `scout-impersonator`, allowed to impersonate users and groups and
to read what the hub's background work needs), puts its token into the hub's
Secret and restarts the hub. Group bindings come only from `--values`, the file
of [Permissions](#9-permissions-on-the-clusters) without `serviceAccount.create: false`.

```bash
curl -fsSLO "https://github.com/vortilis/vsb/releases/download/v$VERSION/add-direct-clusters.sh"
chmod +x add-direct-clusters.sh

./add-direct-clusters.sh --context hub -n "$NS" --values rbac-prod.yaml prod-eu   # add, or update
./add-direct-clusters.sh --context hub -n "$NS" --list
./add-direct-clusters.sh --context hub -n "$NS" --remove prod-eu
```

It shows what it will create and asks for `yes` (`--yes` without a terminal).

- Each context must be cluster-admin on its cluster
  (`kubectl --context prod-eu auth can-i '*' '*' --all-namespaces` says `yes`).
  The cluster appears in the hub under the context's name.
- The cluster's address must be reachable from the hub's pods: pass `--server`
  when it differs from the context's. A local address such as
  `https://0.0.0.0:6443` or `127.0.0.1` of a cluster in Docker, such as kind, is not; the
  script refuses it. For such a cluster on the hub's Docker network, use its
  server container's address and port 6443.
- A cluster that already has `vorpilot-rbac-bootstrap` for this hub, under any
  release name, keeps that release: the script upgrades it with `--values`, and
  the file replaces its bindings as a whole. Start the file from
  `helm get values <release> -n kube-system --kube-context prod-eu -o yaml`.
- A cluster another hub already reaches directly: pass names of this hub's own,
  `--release vorpilot-rbac-bootstrap-b --service-account scout-impersonator-b`
  (and the same with `--remove`). With the defaults the script would take over
  the other hub's release; it refuses a release that holds another
  ServiceAccount.
- `--list` shows the clusters in the hub's Secret, not whether the hub reaches
  them. The hub restarts and lists them in its cluster selector a minute later;
  an unreachable one shows there as unhealthy.

Credential plugins (`gke-gcloud-auth-plugin`, `aws eks get-token`, `kubelogin`)
do not matter: the hub uses the ServiceAccount token. A cluster is connected one way: the script
refuses a cluster that runs an agent.

## 12. For the users

- **Port forwarding.** The first port forward offers **Download vorpf**. The
  helper is also on [its releases](https://github.com/vortilis/vorpf/releases/latest):

  | System | File |
  |---|---|
  | macOS 12+, Apple Silicon or Intel | [vorpf-darwin-universal.dmg](https://github.com/vortilis/vorpf/releases/latest/download/vorpf-darwin-universal.dmg) |
  | Windows 10 or 11, x64 | [vorpf-windows-amd64-setup.exe](https://github.com/vortilis/vorpf/releases/latest/download/vorpf-windows-amd64-setup.exe) |
  | Linux amd64 | [.deb](https://github.com/vortilis/vorpf/releases/latest/download/vorpf-linux-amd64.deb), [.rpm](https://github.com/vortilis/vorpf/releases/latest/download/vorpf-linux-amd64.rpm) |
  | Linux arm64 | [.deb](https://github.com/vortilis/vorpf/releases/latest/download/vorpf-linux-arm64.deb), [.rpm](https://github.com/vortilis/vorpf/releases/latest/download/vorpf-linux-arm64.rpm) |

  `SHA256SUMS` beside them lists their hashes. A port forward opened in the
  browser then shows up as a local port on the user's computer.

  One port forward carries at most 32 connections at once
  (`maxConnectionsPerSession`, step 4). A connection over the limit waits in
  `vorpf` until another one closes, for at most 10 seconds after the port
  forward filled up, and is closed if none does. A finished connection keeps
  its place for about a second, so a client that opens many short connections
  in a burst may wait briefly. `vorpf` 0.4.2 and older close such a connection
  at once.

  `vorpf` trusts the hub's certificate only if the operating system does: a
  certificate the browser was told to accept anyway is not enough, and the
  port forward then never connects (the session appears in the hub, no traffic
  flows). With a private CA, mark it trusted for SSL on each user's computer:
  macOS — Keychain Access, the CA → Trust → Always Trust, or
  `security add-trusted-cert -r trustRoot -p ssl -k ~/Library/Keychains/login.keychain-db ca.pem`;
  Windows — import it into "Trusted Root Certification Authorities"; Linux —
  the distribution's CA store (`update-ca-certificates`, `update-ca-trust`).
- **kubectl, Lens, k9s.** Settings → kubectl access: download the kubeconfig,
  or copy the setup command for the user's shell. The user needs kubectl access
  on the cluster (Cluster visibility).
- **Desktop.** People who prefer the desktop app can keep using
  [VorPilot Desktop](https://vortilis.com/download/) with the hub's kubeconfig.

## Security: what the hub can do on your clusters

The hub is trusted by every cluster connected to it. Protect it like a
cluster-admin account of all of them.

**How it works.** On each cluster the hub has a ServiceAccount: `vorp-access`
with an agent, `scout-impersonator` on a direct cluster. With it the hub sends
each user's request as that user and their groups, and the cluster's RBAC
decides. The hub never sends a user or group name that starts with `system:`.

**What the cluster does not check.** That last rule is the hub's own. The
ServiceAccount may act as any user and any group, so whoever takes over the hub,
or reads its tokens, has full access to every connected cluster. This is true for
every Kubernetes version: constrained impersonation, on by default since 1.36,
can refuse `system:masters`, but not other names that lead to the same access.

| | With an agent | Direct cluster |
|---|---|---|
| Token on the hub | Secret in `vorp-agent-registry` | Secret `scout-kubeconfig` in the hub's namespace |
| A copied token works for | up to 1 hour by default | until you delete it |
| Without acting as anyone, it reads | pods, nodes, services, role bindings, metrics | most resources, all Secrets included |

**Protect the hub**

- Run it on a cluster that only administrators can change.
- Let nobody else read Secrets, run `exec` or create pods in the hub's namespace
  and in `vorp-agent-registry`.
- Turn on encryption of Secrets at rest on the hub's cluster, and protect its
  etcd backups.
- Connect clusters through agents; use direct clusters only where an agent
  cannot run.
- Keep the clusters' audit logs outside the hub. They name both the
  ServiceAccount and the user it acted as.

**Cut the hub off.** If you suspect the hub, stop it first, then remove its
access on each cluster. Run this with your own kubeconfig, not through the hub:

```bash
kubectl -n "$NS" scale deployment --all --replicas=0       # on the hub's cluster
helm uninstall vorp-agent -n vorp-agent                    # a cluster with an agent
helm uninstall vorpilot-rbac-bootstrap -n kube-system      # a direct cluster
```

A copied token stops working at once, but a request already open with it, such
as a watch or a shell, goes on until it ends: restart the cluster's API server if
you can. Then look in the audit logs for what these ServiceAccounts did, and
replace the Secrets they could have read.

## Upgrades

Upgrade with the values file you installed with, or with
`--reset-then-reuse-values`; plain `--reuse-values` keeps the previous chart's
defaults, such as pinned image versions with security fixes:

```bash
helm repo update vorpilot
helm upgrade vorpilot vorpilot/vorpilot-server --version <new version> \
  --namespace "$NS" -f vorpilot-values.yaml
```

The hub's version decides its agents' version: "Connect a cluster" writes
commands for the hub's own. Each release's notes say what to do first, if
anything.

A release with plain `--reuse-values` from a chart before Envoy Gateway's own
keepalive field stops with `gateway.clientKeepalive.timeout (30s) must be below
its interval`: the values file or `--reset-then-reuse-values` takes the new
default, 29s.

### Default access and older versions

A hub of 0.19 or earlier keeps the default access you have set (step 10) but
does not apply it: clusters without a rule of their own go back to
"admins only" with an agent and to "every signed-in user" for direct clusters.
It does apply the kubectl part: with "Everyone who sees the cluster", every
signed-in user has kubectl on those direct clusters too. Set the default after
the upgrade has finished on every pod. Before you roll back to such a version,
give the direct clusters that must stay closed rules of their own.

### Upgrading from 0.17 or earlier

From 0.18 a license belongs to one hub: its cluster and its namespace. The hub's
ID (HWID) changes with that, so the hub needs a new key. It is not blocked
meanwhile: it works for up to 10 people at a time, and `kubectl` leases last at
most 72 hours.

When the rollout has finished (`kubectl -n "$NS" rollout status deploy/scout`),
open **Admins area → License** and choose **Get a free key**: a key for this hub,
up to 99 people. The old key stays unused. If more than 10 people work at the time
of the upgrade, do it right away.

With `scout.licensing.uiHidden: true` there is no License tab: upgrade with
`false`, do the above, then set `true` again. An air-gapped license needs a new
file, issued for the ID the License tab shows after the upgrade.

`kubectl` through the hub now counts as a use of the hub: a person who works only
in `kubectl` holds a seat too. Where the CRDs belong to a `vorpilot-crds`
release, upgrade that release first.

### Upgrading from 0.16 or earlier

From 0.17 a cluster can run several hubs. The upgrade itself is the
usual one; what changes on the way, and what to do when the hub stops and says
why, is below.

**One hub in the cluster.** Nothing to do besides the upgrade above. On the way:

- the hub's CRDs get a schema revision (`vortilis.com/schema-revision`);
- the agents' registry namespace records the hub that serves it (ConfigMap
  `vorpilot-registry-owner`);
- the hub's ClusterRoles and ClusterRoleBindings get new names; Helm creates
  the new ones before it deletes the old ones.

The PriorityClass, the agents and the kubeconfigs your users downloaded stay as
they are. Check:

```bash
# scout-tunnel-gateway with agents, scout-kube-proxy with kubectl access
for d in scout scout-tunnel-gateway scout-kube-proxy; do
  kubectl -n "$NS" get deploy/$d >/dev/null 2>&1 && kubectl -n "$NS" rollout status deploy/$d
done
kubectl get crd kubeaccesstokens.kubeaccess.vortilis.com \
  -o jsonpath='{.metadata.annotations.vortilis\.com/schema-revision}{"\n"}'   # a number
kubectl -n vorp-agent-registry get configmap vorpilot-registry-owner \
  -o jsonpath='{.data.hub-namespace}{"\n"}'   # $NS; your agents.registry.namespace if you set one
```

The agents show as connected in **Admins area → Cluster agents**, and `kubectl`
with a kubeconfig from before the upgrade still works.

**The hub's CRDs came from elsewhere** — `agents.crd.create: false` (the
registrations' CRD installed apart), `crd.create: false` for kubectl access or
user groups, or a GitOps tool. The hub checks every CRD it writes before it
serves: by its revision, or — without one — by its schema, which must have
every field of this version's. When one does not pass:

- `helm upgrade` stops before anything changes: `CRD … belongs to … at schema
  revision N; this hub needs M`. Run the command the message gives — it installs
  the chart `vorpilot-crds`, which takes the CRDs over — then the upgrade again:

  ```bash
  helm install vorpilot-crds oci://ghcr.io/vortilis/charts/vorpilot-crds --version "$VERSION" \
    --namespace vorpilot-crds --create-namespace --take-ownership
  ```

  `--take-ownership` needs Helm 3.17 or later. With an older Helm, hand the
  CRDs over first:

  ```bash
  for crd in remoteclusterregistrations.agents.vortilis.com kubeaccesstokens.kubeaccess.vortilis.com \
      kubeaccessgrants.kubeaccess.vortilis.com usergroups.identity.vortilis.com; do
    kubectl get crd "$crd" >/dev/null 2>&1 || continue
    kubectl annotate crd "$crd" --overwrite meta.helm.sh/release-name=vorpilot-crds \
      meta.helm.sh/release-namespace=vorpilot-crds
    kubectl label crd "$crd" --overwrite app.kubernetes.io/managed-by=Helm
  done
  ```

- When the CRD carries no revision (installed before revisions existed) and
  lacks fields, or the hub was applied without Helm's checks (`helm template`,
  GitOps), the new pods wait, not ready, while the old ones serve on; their log
  says which CRD and what to do. Upgrade the CRDs (`vorpilot-crds`, or the hub
  that owns them) and the pods become ready within a minute.

**The hub stopped on its agents' registry.** `helm upgrade` stops with
`registry namespace … belongs to the hub in namespace …`, or (GitOps) the
`scout-tunnel-gateway` pods stay not ready with the same line in their log.
Two hubs used one registry namespace: their agents' data is mixed there and
nothing tells it apart. Keep the registry with the hub whose agents it holds,
give the other hub a namespace of its own (`agents.registry.namespace`) and
connect its clusters again (step 8). A binding left behind by a hub whose
namespace you deleted without `helm uninstall` does not count: the gateway logs
it, delete it with `kubectl -n <registry namespace> delete rolebinding <name>`.

**Going back to an older version.** Use `helm upgrade --version <older>` with
your values file: the hub leaves CRDs newer than itself in place, and older hubs
work with newer CRDs. `helm rollback` instead applies the old release as it was
stored, its older CRDs included, which drops the fields only the newer version
knows; once `vorpilot-crds` owns the CRDs, it also takes them back from it —
after a rollback, run `helm upgrade vorpilot-crds` with its version again.

### Several hubs in one cluster

Each hub keeps its own namespace, users, license and agents. What they share is
the cluster's CRDs, one set for all hubs, which `vorpilot-crds` owns:

1. Install `vorpilot-crds`, at the version of the newest hub, taking the CRDs
   over from the hub that installed them (the `helm install … --take-ownership`
   command above).
2. Upgrade the hub that is there. It no longer renders the CRDs: they stay.
3. Install the second hub as in steps 3–7, in a namespace of its own. What
   differs from the first hub:

   - its own hostnames — the UI and, with agents, the agents' control and
     tunnel — and its certificate;
   - its own client in the identity provider, with the second hub's
     `https://<host>/oauth2/callback` as redirect URI; its Secret
     `vorpilot-oidc` holds that client's secret and a new cookie key;
   - its own license, if more than 10 people use it at a time (step 7): a key is
     for one hub;
   - a registry namespace of its own, and — if its agents will run on
     clusters where the first hub's agents run — its own namespace for them,
     which `agents.gateway.routeDomain` names.

   ```yaml
   namespace: vorpilot-b
   gateway:
     hostname: vorpilot-b.example.com
   certificate:
     dnsNames: [vorpilot-b.example.com]
   idp:
     oidc:
       clientId: vorpilot-b            # the second hub's client
   oauth2Proxy:
     config:
       redirectUrl: https://vorpilot-b.example.com/oauth2/callback
   agents:
     enabled: true
     registry:
       namespace: vorp-agent-registry-b
       createNamespace: true
     gateway:
       routeDomain: vorp-agent-b.svc.cluster.local   # agents in namespace vorp-agent-b
       ingress:
         enabled: true
         controlHostname: agents-b.example.com
         tunnelHostname: tunnel-b.example.com
   ```

   The release may have the first hub's name: the names of its cluster-wide
   objects carry its namespace. `crd.create` can stay as it is — the hub
   leaves the CRDs to `vorpilot-crds` — except under GitOps (below). Its
   "Connect a cluster" command then installs the agent into `vorp-agent-b`
   next to the first hub's agent.
4. On clusters that both hubs reach, the group bindings of each agent (or of
   each `vorpilot-rbac-bootstrap` release) carry their release's name and do
   not collide. Two hubs with the same group prefix give a group the same
   permissions there. On a cluster that both hubs reach directly, the second
   hub's release and identity need names of their own:
   `add-direct-clusters.sh --release vorpilot-rbac-bootstrap-b
   --service-account scout-impersonator-b` (step 11).

Upgrade `vorpilot-crds` before the hubs, to the version of the newest hub: a
hub on CRDs older than itself does not serve. The CRDs only ever gain fields, so
older hubs keep working with newer CRDs.

Helm checks the registry namespace and the owners of the CRDs and the
PriorityClass as it renders; the account running `helm` needs to read CRDs,
PriorityClasses, ServiceAccounts, and the RoleBindings and ConfigMaps of the
registry namespace (a cluster admin can).

**Argo CD** renders without reading the cluster, so these checks happen in the
pods instead (Flux runs Helm against the cluster, so there they work as with
`helm`):

- set `agents.crd.create`, `scout.kubeAccess.crd.create` and
  `scout.userGroups.crd.create` to `false` on every hub, and deploy
  `vorpilot-crds` as an application of its own, synced before the hubs;
- set `priorityClass.name` per hub when two hubs share a release name;
- sync the hubs with `PruneLast=true`, so renamed RBAC objects are created
  before the old ones go;
- a second hub pointed at the first hub's registry namespace by mistake does
  not serve, but its Role there lets its gateway read the first hub's agent
  credentials until you fix its values.

### Envoy Gateway

The hub needs Envoy Gateway 1.9 or later. To move one you installed with step 1
to 1.10, apply its CRDs first, then upgrade the controller: `helm upgrade` never
updates a chart's CRDs. `--reset-then-reuse-values` keeps your settings but
takes the new chart's images; plain `--reuse-values` would keep running the old
controller image.

```bash
helm pull oci://docker.io/envoyproxy/gateway-helm --version v1.10.0 --untar --untardir eg-v1.10.0
kubectl apply --server-side --force-conflicts -f eg-v1.10.0/gateway-helm/charts/crds/crds/gatewayapi-crds.yaml
kubectl apply --server-side --force-conflicts -f eg-v1.10.0/gateway-helm/charts/crds/crds/generated
helm upgrade eg oci://docker.io/envoyproxy/gateway-helm --version v1.10.0 \
  --namespace "$EG_NS" --reset-then-reuse-values
kubectl -n "$EG_NS" rollout status deploy/envoy-gateway
kubectl -n "$NS" get gateway,httproute,tlsroute,clienttrafficpolicy   # Programmed / Accepted
```

The order against a hub upgrade does not matter: this chart works with both 1.9
and 1.10. Earlier instructions turned on
`config.envoyGateway.extensionApis.enableEnvoyPatchPolicy`; the hub no longer
uses it, and it can stay or go.

## Removal

```bash
helm uninstall vorpilot --namespace "$NS"
```

`scout-kubeconfig` and `vorpilot-oidc` are not part of the chart: delete them
yourself. Helm keeps the agents' registry namespace and the CRDs
(`kubeaccessgrants`, `kubeaccesstokens`, `remoteclusterregistrations`,
`usergroups`), so the data survives a reinstall; delete them to remove
everything. On a cluster with several hubs, `vorpilot-crds` keeps them in the
same way. Uninstall `vorpilot-agent` (namespace `vorp-agent`) and
`vorpilot-rbac-bootstrap` (namespace `kube-system`) on the clusters that have
them.
