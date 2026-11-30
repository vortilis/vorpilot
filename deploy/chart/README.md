# vpce

VorPilot Server CE: the VorPilot web UI for a team's Kubernetes clusters,
served from inside a cluster behind sign-in with your OIDC provider. Free and
open source.

Everyone who signs in works with the installation's own permissions — Scout's
ServiceAccount, or the credentials of the clusters you add. Server CE does not
act as each user, so let in only the people who should have those permissions
(`oidc.allowedGroups`) and keep the permissions as small as the team needs.

## What it installs

- Scout, the Kubernetes access server, with the clusters it shows: its own
  cluster through its ServiceAccount (`view` by default) and, if you add them,
  the clusters of a kubeconfig Secret.
- The web UI.
- Envoy, serving both over gRPC-Web, and oauth2-proxy, which signs users in
  with your OIDC provider.
- A Gateway API Gateway, or a route on a Gateway of yours, and NetworkPolicies
  that let only Envoy reach the rest.

One installation per namespace: the resource names are fixed.

## Requirements

- Kubernetes 1.29 or later.
- A Gateway API controller, Envoy Gateway by default (`gateway.className`).
  gRPC-Web streams need HTTP/2 end to end, so there is no Ingress option.
- An OIDC client whose redirect URI is `https://<gateway.hostname>/oauth2/callback`.
- A certificate for the hostname: a cert-manager ClusterIssuer with a DNS-01
  solver (`tls.clusterIssuer`), or a Secret of yours (`tls.secretName`).
- A network plugin that enforces NetworkPolicy, or `networkPolicy.enabled:
  false` where something else isolates the namespace.

## Install

Set at least `gateway.hostname`, `oidc.issuerUrl`, `oidc.clientId`, the
client's secret (`oidc.existingSecret`, or `oidc.clientSecret` and
`oidc.cookieSecret`) and who gets in (`oidc.allowedGroups`, or
`oidc.allowAnyUser`), then:

```bash
helm install vpce oci://ghcr.io/vortilis/charts/vpce --version <version> \
  --namespace vp-ce --create-namespace -f values.yaml
```

Chart version X runs the VorPilot images tagged X; pin `--version`. Every value
is described in `values.yaml` (`helm show values`).

## Main settings

- `scout.clusterAccess`: the ClusterRole of Scout's own cluster (`view`, `edit`
  or `admin`; exec into pods and other changes need `edit` or more), and a
  Secret with more clusters (a gzip-compressed kubeconfig under the key
  `kubeconfig.gz`, with tokens or certificates: the image has no cloud CLIs).
- `oidc`: the provider, its scopes and claims, and the gate.
- `scout.helmSources` and `scout.artifactHub`: where the Helm pages look for
  charts. Empty and off by default: Scout then makes no outbound request for
  charts.
- `imagePullSecrets`: images from a private registry or mirror.
- `scheduling`, `vpa`, `networkPolicy`: placement, resources and network
  isolation of the pods.

## Upgrade

Upgrade with the values file you installed with, or with
`--reset-then-reuse-values`. Plain `--reuse-values` also keeps the previous
chart's defaults, so changed defaults, such as the pinned Envoy and
oauth2-proxy images with their security updates, are not applied.
