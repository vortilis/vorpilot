# Quickstart

Two ways to see VorPilot working on your machine: build and run the Desktop
app, or start a demonstration of Server CE with Docker Compose. To install
Server CE for real, see [deploy/docs/server-ce.md](deploy/docs/server-ce.md).

## Desktop: build and run

You need:

- Git, `make`, Node.js 22 and a Go of any recent version: the build installs
  the exact Go and Wails CLI it pins (`scripts/go-toolchain`) with the Go it
  finds first;
- on macOS, the Xcode Command Line Tools (`xcode-select --install`);
- on Linux, a C toolchain, GTK 3 and WebKitGTK 4.1 (on Debian and Ubuntu:
  `build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev`);
- on Windows, Git Bash (or MSYS2) with `make`, and the WebView2 runtime that
  Windows 10 and 11 already have. The build scripts are POSIX shell; this path
  has not been tested — macOS and Linux are.

```bash
git clone https://github.com/vortilis/vorpilot.git
cd vorpilot
make desktop
```

The app is in `desktop/build/bin/`: `VorPilot.app` on macOS, `vorpilot.exe` on
Windows, `vorpilot` on Linux. It reads your kubeconfig (`~/.kube/config`, or the
files you pick in Settings → Kubeconfig) and shows its clusters with your own
credentials.

To work on the code, `make desktop-dev` runs the app with live reload of the web
UI. [CONTRIBUTING.md](CONTRIBUTING.md) lists the tests and the other targets.

## Server CE: a demonstration with Docker Compose

`deploy/demo/compose.yaml` starts everything Server CE needs on one machine:

- a small Kubernetes cluster (k3s) with a few workloads to look at;
- an identity provider: Dex, with a directory of two people (glauth);
- Server CE as its chart runs it: Envoy, oauth2-proxy, Scout and the web UI,
  from the published images.

You need Docker with Compose v2 that can run a privileged container (Docker
Desktop, OrbStack, Colima or Docker Engine on Linux), and the ports 8443 and
5556 free on your machine.

```bash
git clone https://github.com/vortilis/vorpilot.git
cd vorpilot
docker compose -f deploy/demo/compose.yaml up -d
```

Open <https://localhost:8443>. The demo serves HTTPS with a certificate it
makes for itself at the first start, so the browser warns about it once: accept
it to continue (HTTPS is there because the UI needs HTTP/2 for its live
streams). Then sign in, password `vorpilot`:

| Email | Group |
|---|---|
| `admin@example.com` | admins |
| `viewer@example.com` | viewers |

Both get in, and both see the cluster `demo` with the same permissions: in
Server CE, the sign-in only decides who gets in, and everyone works with the
installation's own credentials (here, the cluster's admin). The first start
takes a minute or two while the cluster pulls its images.

The demo runs the newest release. To run another one, set its version:
`VORPILOT_VERSION=0.12.1 docker compose -f deploy/demo/compose.yaml up -d`. To
run images you built (`make images`), set `SCOUT_IMAGE` and `FRONTEND_IMAGE`.

Stop it and remove everything it created:

```bash
docker compose -f deploy/demo/compose.yaml down -v
```

The demo is for your own machine only: its passwords and secrets are fixed and
published here, its certificate is self-signed, and the cluster runs in a
privileged container. For a real installation on your cluster with your own identity
provider, see [deploy/docs/server-ce.md](deploy/docs/server-ce.md); for the
edition with per-user identity, see [VorPilot Server](https://github.com/vortilis/se).
