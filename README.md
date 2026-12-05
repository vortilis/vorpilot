<p align="center">
  <img alt="VorPilot" src=".github/readme/logo.png" width="96">
</p>

<h1 align="center">VorPilot</h1>

<p align="center">
  <b>The open-source Kubernetes client that keeps your hands on the keyboard: <code>kubectl</code>, but with hands.</b><br/>
  Free · Apache 2.0 licensed · macOS, Windows and Linux, and in the browser for your team · <a href="https://vortilis.com">vortilis.com</a>
</p>

## Introduction

`k9s` taught us to do everything from the keyboard. Lens showed how much a client can cover: many clusters, CRDs, the whole API. VorPilot keeps both and adds the operations they leave to shell aliases: suspending a workload or a whole namespace and bringing it back as it was, showing what a workload really depends on, acting on hundreds of resources at once, browsing a container's files and putting a debug pod on a node.

The Desktop app is native, not Electron, and needs no account: it reads your kubeconfig and talks to your clusters directly. The same UI runs in your cluster as Server CE, for your team in the browser behind your company sign-in.

## A quick tour

Recorded in the browser on the [Server CE demo](QUICKSTART.md#server-ce-a-demonstration-with-docker-compose); the Desktop app is the same UI. Each part is in another of the themes: Dark, Monokai and Dracula.

**Find what is wrong and what it depends on**

<p align="center"><img alt="Filtering to a failing pod, its details, the dependency graph of a Deployment and the inventory of a namespace" src=".github/readme/tour-1-explore.gif"></p>

**Make it yours**

<p align="center"><img alt="Columns hidden from the header menu, a node label added as a column and dragged next to NAME, a Quick Access slot and a short name used in command mode" src=".github/readme/tour-2-customize.gif"></p>

**Act on it**

<p align="center"><img alt="Suspending and resuming Deployments, live logs, retriggering a Job, the container file browser and a Helm release with its history and values" src=".github/readme/tour-3-act.gif"></p>

What the tour shows:

- typing to filter a table, and a failing pod's details with the reason it cannot start;
- command mode (`:namespaces`) and quick-access slots on the number keys;
- the dependency graph of a Deployment: its Service, EndpointSlice, autoscaler, disruption budget, config, secret and ServiceAccount;
- the inventory of a namespace: every kind of resource in it, with counts;
- columns shown or hidden from the menu on the table header, and a node label (here a cloud provider's node pool) turned into a column and dragged next to NAME;
- a resource kind added to Quick Access, and a short name of your own (`:dp`) for it;
- suspending a selection of Deployments and resuming them to their own replica counts;
- live logs of a workload;
- retriggering a finished Job from the Job itself;
- browsing the files of a running container;
- a Helm release with its history and values.

Not in the tour, because they are Desktop-only: the built-in shell that opens set to the selected cluster's context, and port forwarding.

## Features

- **Keyboard first**: command and filter modes (`:pods`, `/filter`), quick-access slots <kbd>1</kbd>–<kbd>9</kbd> and actions that depend on the resource kind (<kbd>⇧E</kbd> edit, <kbd>⇧L</kbd> logs, <kbd>⇧S</kbd> exec or scale). <kbd>F1</kbd> shows the full map; the app shows shortcuts as you go.
- **Many clusters, many kubeconfigs**: every context of every kubeconfig file you pick, merged the way `kubectl` merges them, each streaming live.
- **Resource graph**: pick a Deployment, Service or Pod and see its owners, Services, Ingress, config, storage, RBAC and scaling, laid out automatically and colored by health.
- **Namespace inventory**: every kind of resource in a namespace on one pane, grouped, with live counts.
- **Filtering that stacks**: type to filter with AND, OR and NOT, add label and field selectors from any chip, and turn any label into a sortable column; favourite views go into numbered slots.
- **Suspend and resume**: Deployments, StatefulSets, ReplicaSets and DaemonSets scale to zero and come back to their own replica counts, one or a selection; a whole namespace, CronJobs included, in one action. The counts are kept on the resources themselves.
- **Bulk actions**: scale, restart, set image, set env, label and delete hundreds of resources at once, a few at a time, with a progress line per resource and a Cancel that stops them.
- **Edits without YAML**: image, env and labels in small forms that apply a minimal patch, secret values masked; a full YAML editor with a diff when you want it.
- **Helm**: every release with its status, history and diffs, the reason a failed release failed, and rollback, upgrade and install from your chart repositories or Artifact Hub, each previewed with the equivalent `helm` command.
- **Cluster health and usage history**: what needs attention in a cluster, and CPU and memory charts from its Prometheus or VictoriaMetrics.
- **Logs and terminals**: live logs with search and ANSI colors, exec into any container, and a built-in shell that opens set to the selected cluster's context.
- **Debugging**: one key puts a privileged toolbox pod on a node, with the host filesystem at `/host` and kubectl, crictl, tcpdump, nsenter and strace; it tolerates any taint.
- **Container file browser**: browse, upload and download files in a running container without `kubectl cp` or tar, with a Cancel for long transfers.
- **Port forwarding** (Desktop), **Job retrigger** and **CronJob trigger**, events, rollouts and a manifest library you deploy with a key.
- **Themes**: Dark, Light, Monokai and Dracula, the editor and terminals included.

What changed in each release is in the [changelog](CHANGELOG.md).

## Installation

### Desktop

The newest release:

| Platform | Download |
|---|---|
| macOS, Apple silicon | [vorpilot-darwin-arm64.dmg](https://github.com/vortilis/vorpilot/releases/latest/download/vorpilot-darwin-arm64.dmg) |
| macOS, Intel | [vorpilot-darwin-amd64.dmg](https://github.com/vortilis/vorpilot/releases/latest/download/vorpilot-darwin-amd64.dmg) |
| Windows | [vorpilot-windows-amd64-setup.exe](https://github.com/vortilis/vorpilot/releases/latest/download/vorpilot-windows-amd64-setup.exe) |
| Linux x86-64 | [vorpilot-linux-amd64.AppImage](https://github.com/vortilis/vorpilot/releases/latest/download/vorpilot-linux-amd64.AppImage) |

On macOS it also installs with [Homebrew](https://brew.sh):

```bash
brew install --cask vortilis/tap/vorpilot
```

The app keeps updating itself; `brew upgrade` leaves it alone.

The macOS app is notarized and the Windows installer signed. The app updates itself from the [releases](https://github.com/vortilis/vorpilot/releases), each of which lists its files' checksums in a signed `checksums.txt`. To build it yourself, see [Building from source](#building-from-source).

### Server CE

To try it on your machine, one `docker compose up` starts a small cluster, an identity provider with two users and Server CE in front of them: see the [quickstart](QUICKSTART.md#server-ce-a-demonstration-with-docker-compose).

To install it on your cluster:

```bash
helm repo add vorpilot https://vortilis.github.io/charts
helm install vpce vorpilot/vpce --version <version> --namespace vp-ce --create-namespace -f vpce-values.yaml
```

[deploy/docs/server-ce.md](deploy/docs/server-ce.md) walks through the prerequisites (Gateway API, certificates, your OIDC provider), the values and adding more clusters. Server CE gives everyone who signs in the installation's own permissions; Server SE acts as each user, connects clusters through agents, forwards ports and serves kubectl through the hub — see [deploy/docs/server.md](deploy/docs/server.md).

## Building from source

VorPilot is Go (Scout, the Kubernetes access server, and the Desktop app's backend with [Wails](https://wails.io)) and [Vue 3](https://vuejs.org) with TypeScript for the UI.

```bash
git clone https://github.com/vortilis/vorpilot.git
cd vorpilot
make desktop          # the Desktop app → desktop/build/bin/
make desktop-dev      # the app with live reload of the UI
make test             # Go tests
make test-frontend    # type-check, lint and unit tests of the UI
```

You need Git, `make`, Node.js 22 and a recent Go; the build installs the exact Go and Wails versions it pins. The [quickstart](QUICKSTART.md#desktop-build-and-run) lists the platform packages.

## Contributing

Issues are very welcome: [open one](https://github.com/vortilis/vorpilot/issues/new/choose) with your OS, the VorPilot version (Settings → About) and your Kubernetes distribution. Pull requests are not accepted — VorPilot is developed outside this repository; [CONTRIBUTING.md](CONTRIBUTING.md) explains how to get a fix in. Security problems go through [SECURITY.md](SECURITY.md).

## License

[Apache License 2.0](LICENSE)
