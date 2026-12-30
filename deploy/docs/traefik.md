# Traefik and other Gateway API controllers

> Verified with Traefik 3.8.0 (Helm chart 43.1.0), Gateway API 1.7.0 (standard
> channel), k3s 1.35.

Server CE and VorPilot Server publish the UI through Gateway API. Envoy Gateway is
the default: the charts tune it through its own policies, and every release is
tested on it. This page installs either edition with **Traefik** instead, and
lists what any other controller must do.

## What the controller must do

- Serve `Gateway` and `HTTPRoute` (`gateway.networking.k8s.io/v1`) and
  terminate TLS on an HTTPS listener.
- Speak HTTP/2 to the backend when its Service port says
  `appProtocol: kubernetes.io/h2c`. The UI's gRPC-Web streams and the
  port-forward helper (`vorpf`, native gRPC) need it: over HTTP/1.1 the helper
  fails with "server closed the stream without sending trailers".
- **VorPilot Server, agents in `gateway` mode:** serve `TLSRoute` `v1` (Gateway API
  1.5 or later, standard channel) and pass TLS through by SNI. Without that,
  use `agents.gateway.ingress.mode: loadBalancer`, which needs no Gateway API
  at all.
- **VorPilot Server, kubectl through the hub:** pass WebSocket upgrades on the HTTP
  route. Only Envoy Gateway also passes SPDY, so with another controller
  `kubectl exec`, `attach`, `cp` and `port-forward` need kubectl 1.31 or later
  and cluster API servers 1.31 or later.
- **VorPilot Server, port forwarding:** put no time limit on reading a request.
  `vorpf` holds one gRPC request open for as long as the port forward lives.
  Traefik ends a request after 60 seconds by default; step 2 turns that off.

## 1. Gateway API CRDs

Traefik 3.8 needs the Gateway API 1.7 CRDs, standard channel:

```bash
kubectl apply --server-side \
  -f https://github.com/kubernetes-sigs/gateway-api/releases/download/v1.7.0/standard-install.yaml
```

## 2. Traefik with the Gateway API provider

```bash
helm repo add traefik https://traefik.github.io/charts
helm install traefik traefik/traefik --version 43.1.0 \
  --namespace traefik --create-namespace \
  --set providers.kubernetesGateway.enabled=true \
  --set gateway.enabled=false \
  --set gatewayClass.enabled=false \
  --set ports.websecure.transport.respondingTimeouts.readTimeout=0s

kubectl apply -f - <<'EOF'
apiVersion: gateway.networking.k8s.io/v1
kind: GatewayClass
metadata:
  name: traefik
spec:
  controllerName: traefik.io/gateway-controller
EOF
```

- `providers.kubernetesGateway.experimentalChannel` is not needed: Traefik
  serves `TLSRoute` `v1` (agents in `gateway` mode) from the standard channel.
  Turn it on only with the experimental-channel CRDs installed: on older
  standard-channel CRDs it waits for routes they don't have and accepts no
  Gateway (the `GatewayClass` stays `Accepted: Unknown`).
- `gateway.enabled=false` and `gatewayClass.enabled=false`: the VorPilot charts
  bring their own Gateways, and the class is the one created above.
- `readTimeout=0s` is for VorPilot Server: without it every port forward through
  `vorpf` ends after 60 seconds. It applies to everything behind the entry point
  `websecure`. Server CE does not need it.
- Traefik publishes every Gateway on its own Service, so the UI and the agent
  hostnames share **one address**: the `EXTERNAL-IP` of
  `kubectl -n traefik get svc traefik`. Traefik writes it into each Gateway's
  status, so external-dns and `kubectl get gateway` see it as usual.

## 3. VorPilot values

Traefik binds a Gateway listener to the entry point with the same port:
`websecure` listens on 8443 inside the pod and is published on 443. The UI
stays at `https://<hostname>/`.

**Server CE** — in the values of [step 4](server-ce.md#4-install), with
`GATEWAY_CLASS=traefik`:

```yaml
gateway:
  className: traefik
  listenerPort: 8443
  envoyGateway:
    enabled: false
```

**VorPilot Server** — in the values of [step 4](https://github.com/vortilis/se/blob/main/docs/server.md#4-install-the-hub), instead
of `className: eg` and `controllerNamespace`:

```yaml
gateway:
  className: traefik
  listenerPort: 8443
  envoyGateway:
    enabled: false
agents:
  gateway:
    ingress:
      mode: gateway        # or loadBalancer: two Services, no TLSRoute
      listenerPort: 8443
```

Everything else is as in the installation guide. The UI listener terminates
TLS and the agents' listener passes it through by SNI; both share
`websecure`.

## 4. Check

```bash
kubectl -n "$NS" get gateway                 # PROGRAMMED True, ADDRESS = Traefik's EXTERNAL-IP
kubectl -n "$NS" get httproute,tlsroute -o wide
curl -sI "https://$HOST/"                    # 302 to your identity provider
```

Then sign in, open a pod's logs and an exec session, and, on VorPilot Server, run
`vorpf` for a port-forward and connect a cluster in `gateway` mode.

## What Envoy Gateway does that Traefik doesn't

`gateway.envoyGateway.enabled: false` leaves out everything only Envoy Gateway
understands. With Traefik:

- **Keepalive pings to clients.** A browser or `vorpf` that goes away without
  closing its connection keeps its streams (and, on VorPilot Server, a port forward
  slot) until the operating system gives up on the connection, up to about
  15 minutes. With Envoy Gateway it is about a minute.
- **HTTP/2 windows of the UI listener.** The charts don't set them. Over a long
  distance, port-forward sessions and file uploads move about one stream window
  per round trip, so their speed depends on the windows Traefik advertises.
  Give the UI listener at least 1 MiB per stream and 4 MiB per connection where
  the controller lets you.
- **A connection limit and idle timeout on the UI listener** (8192
  connections, 5 minutes idle with Envoy Gateway). Traefik's entry point has
  its own idle timeout (`ports.websecure.transport.respondingTimeouts.idleTimeout`
  in its chart). Long-lived UI streams need no timeout changes: they carry
  their own heartbeats. Port forwards need `readTimeout=0s` (step 2).
- **VorPilot Server: limits on the agents' proxy** (connections, TCP keepalive). The
  hub's own limits still apply (`agents.gateway.enrollment.maxControlConnections`,
  `agents.gateway.tunnel.maxAgentConnections`), and it pings agents every 30 s.
- **The proxy's replicas, placement and autoscaler** (`gateway.replicas`,
  `gateway.scheduling`, the proxy's VPA). Size and place Traefik through its own
  chart.

Request headers whose name has an underscore are dropped by the installation's
internal Envoy with any controller.

## Upgrading Traefik

Apply the Gateway API CRDs Traefik's release notes name before upgrading
Traefik itself; Traefik 3.8 (chart 43) needs 1.7. The VorPilot charts work with
any Gateway API from 1.5 on.
