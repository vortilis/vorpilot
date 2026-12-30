# Changelog

All notable changes to the VorPilot open core — VorPilot Desktop and VorPilot
Server CE — are documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

A `vX.Y.Z` tag of this repository releases Server CE and the Desktop app
together, as one release. Each release needs a `## [X.Y.Z] - YYYY-MM-DD`
section here: CI refuses a tag without one, and the section becomes the
release's notes. Entries under a version go into
subsections named after what they change:

- `### Server CE — added` (also `changed`, `deprecated`, `fixed`, `removed`,
  `security`)
- `### Desktop — added` (and the same kinds)
- `### Desktop and Server CE — added` (and the same kinds): shared code, such
  as the web UI or Scout

No other `###` heading is accepted in a version's section. What the Desktop
app tells its users after an update is not this file but its own notes,
`frontend/src/features/whatsnew/releases.ts`.

## [Unreleased]

## [0.21.0] - 2026-12-30

### Desktop and Server CE — changed

- Dates are in American English, whatever the language of the system or the browser.

### Server CE — security

- Terminal session IDs are random.
- The web UI cannot be shown inside another site's frame.

### Server CE — removed

- API methods no client used: the list of subscriptions and uploads in chunks.

## [0.20.0] - 2026-12-27

### Server CE — changed

- An empty cluster list says who gives access.

## [0.19.0] - 2026-12-26

### Desktop and Server CE — added

- Cluster Dashboard has a Node groups tab: CPU and memory of the nodes over time, allocatable, requested and used, grouped by node labels such as the node pool or the zone.
- Node groups show what cloud nodes are estimated to cost, per day and per month, from public AWS, Azure and Google Cloud prices.
- Click a usage chart to see it large, with axes and a legend; the arrow keys go through the other charts.
- Topology shows who network policies let in to each Service: no one, or only some.
- Topology supports the Gateway API: gateways, listener sets and routes.
- Debug on a pod or a container adds an ephemeral debug container to the running pod and opens a terminal in it. Choose its image, target container, permissions and how long it runs. Exec offers it when an image has no shell.

### Server CE — added

- The `SCOUT_DEBUG_IMAGE` setting names the image the Debug dialog offers, for clusters that cannot pull from Docker Hub.

### Desktop and Server CE — changed

- Deploy Manifest: a field you delete from a manifest is removed from the object in the cluster too, as with `kubectl apply`, and is listed before anything is written. Fields that others manage stay.
- Deploy no longer conflicts with changes made by the create form or the YAML editor.
- Topology options are a panel over the graph and apply at once. The check of network policies is on by default.
- Logs without Wrap: one line is one row, and a very long line ends with "…". The footer says how many lines are cut.

### Desktop — changed

- Windows: the installer carries a current WebView2 installer.

### Desktop and Server CE — removed

- Settings: the Apply Settings section.

### Server CE — removed

- The `SCOUT_FIELD_MANAGER` setting. Deploy always writes as `kubectl-client-side-apply`.

### Desktop and Server CE — fixed

- Usage charts: memory no longer jumps when pods or nodes are replaced, and the cluster's history keeps nodes that are gone.
- Topology links StatefulSets to their volumes, shows what uses a persistent volume, and shows the Ingresses of a workload.
- Topology names the resources it could not load, and why.
- Topology shows pods when asked to.
- Create forms send text with leading tabs, line separators or control characters as typed.
- The YAML editor opens and saves objects whose text holds control characters or line separators.
- YAML editor: "Overwrite with my changes" replaces the whole object, removed lines included, and works in the Full view.
- YAML editor: saving from the Clean view keeps the `last-applied-configuration` annotation and the status of custom resources.
- Apply conflicts name the owner of every field.
- YAML editor: when some of several objects are not applied, they are named and your text stays in the editor.
- YAML editor: "Discard my changes, reload latest" no longer leaves the editor empty.
- YAML editor: a status change alone is no longer a conflict, and after a save the editor shows the object as it is in the cluster.
- Logs, events and node metrics resume within seconds after a long sleep.
- Logs: lines are no longer lost or repeated, after a restart, a lost connection or sleep too.
- Logs: the last lines of a pod that is being stopped are shown.
- Logs: lines of several pods and containers are in time order, so a busy one no longer hides the others.
- Logs of a workload: the Pod filter works.
- Logs: a larger Buffer loads the older lines, and all of them can be scrolled to.
- Logs: toggling Wrap keeps your place.
- Logs: search and Wrap no longer freeze the window on a large buffer.
- Logs in the bottom panel fit its size after switching tabs, and follow new lines after the panel is reopened.
- Exec opened for a container no longer ends up in the pod's default container when the pod could not be read.
- Terminals no longer go blank or lose output when the panel is collapsed or moves to the other side.

### Desktop — fixed

- Windows: the app is in the list of installed apps, with its version, and can be uninstalled there.

### Server CE — fixed

- A browser tab that stops reading no longer holds up live updates for other users.

## [0.18.0] - 2026-12-24

### Desktop and Server CE — changed

- The Permissions report is fast on clusters with many namespaces, shows cluster-wide permissions apart from each namespace's own, and names the objects a role is limited to. The Aggregated view is gone.

## [0.17.1] - 2026-12-23

### Desktop and Server CE — changed

- Cluster Health is now Cluster Dashboard, at a new address; an old link to it opens the cluster's default view.
- The reports sit at the bottom of the sidebar, apart from the scrolling navigation, in a section that collapses; pinning reports is gone.
- The usage history draws bars, each the peak of its interval, half as many as before (`SCOUT_METRICS_STORE_HISTORY_POINTS` defaults to 120).

### Desktop and Server CE — fixed

- The Helm upgrade preview no longer refuses a client-side release whose new chart replaces a field.

## [0.17.0] - 2026-12-22

### Desktop and Server CE — added

- Create pages for Namespaces (Pod Security levels, default NetworkPolicies), ServiceAccounts, StorageClasses, ResourceQuotas and LimitRanges.
- Deploy, saving YAML, create and the actions' confirmations show the warnings the API server returns, such as a deprecated API; a create whose dry run draws warnings waits for Create anyway.
- Helm: a release's page shows an operation that is still running as progress, not as a failure, and refuses rollback, uninstall and API mapping until it ends.

### Server CE — added

- The browser asks before a reload or a closed tab while a bulk action, a drain or a Helm operation is under way.

### Desktop — fixed

- Exec credential plugins are no longer launched in the background while a cluster's API server does not answer, and background launches run at low priority, one per CPU at a time.

## [0.16.0] - 2026-12-20

### Desktop and Server CE — added

- Create opens a page for the kind instead of a dialog: Deployments, StatefulSets, DaemonSets, Jobs and CronJobs with containers, probes, hooks, security, scheduling and volumes; ConfigMaps and Secrets; Services and Ingresses; PersistentVolumeClaims and HorizontalPodAutoscalers; NetworkPolicies and PodDisruptionBudgets; Roles, ClusterRoles and their bindings. Any other kind gets a page built from its OpenAPI schema. A page previews the manifest and checks it with a dry run before it creates.
- Helm: a release whose records use APIs the cluster no longer serves can be mapped to served ones, as `helm mapkubeapis` does, a release stuck pending included.
- Helm: the upgrade, values, rollback and uninstall dialogs list what the operation deletes and what goes with it (a CRD's objects, a namespace's contents, a volume's data); a chart upgrade lists the defaults it changes.
- Upgrade tab: webhooks, APIs and conversions whose backend runs but serves nothing.

### Desktop and Server CE — fixed

- Helm: a chart that renders a List (per-replica Services or Ingresses) is no longer refused.

### Desktop — added

- Add from cloud: the GKE and EKS clusters your gcloud and aws identities can see, added to your kubeconfig. An identity remembered for sync lets Sync cloud clusters add new clusters, update changed addresses and certificates and offer to remove deleted ones, with Undo.
- A cluster's page signs in through its cloud's CLI when the session has expired, and says when the cluster refuses an identity whose session is valid, with what to give the administrator.

### Desktop — fixed

- The login shell is read once at start with a deadline; a slow or broken startup file is named in a banner instead of cloud CLIs not being found.

## [0.15.0] - 2026-12-14

### Desktop and Server CE — added

- An Upgrade tab in Cluster Health: what a Kubernetes upgrade would break, one minor version at a time — version support dates, kubelet skew, removed APIs and who still uses them, drain blockers, chart `kubeVersion`, node OS and runtime, kube-proxy mode, removed in-tree volume plugins.
- The Upgrade tab checks EKS add-ons and third-party components (cert-manager, ingress-nginx, cluster-autoscaler and others) against the Kubernetes versions their projects support, and warns about webhooks, APIs and conversions whose backend is gone.
- The Upgrade report can be viewed, copied or saved as Markdown.

### Desktop and Server CE — changed

- A resource's detail page shows the same action toolbar as the table instead of an Actions menu.
- Deploy forces a change only when the confirmation's checkbox is set, and reads manifests as kubectl does (Lists, flow YAML, `---` separators).

### Desktop and Server CE — fixed

- A drilldown no longer shows every pod for a moment before the filtered list.
- Deploy no longer loads forever for a type the cluster does not serve or a cluster that is not available.
- Logs: a cluster that rejected its credentials stops the panel with Retry; a reopened stream keeps the selected time range.
- Closing a terminal ends its shell in the container; a terminal closed by the app says why.
- Suspend and Resume retry a conflicting write instead of failing.
- A client certificate renewed on disk is used by clusters and port-forward without a restart.

## [0.14.3] - 2026-12-09

### Desktop — added

- A Clusters report (Reports → Clusters): every cluster of the kubeconfig as a card with its state, provider, version and API server, and node facts read in the background; search, Problems / Reachable filters, grouping by provider or state. A cluster's page shows its connection, sign-in and live facts, and "How to fix" with copyable commands for each cloud.
- A cluster that does not answer shows its page — the cause and the commands that fix it — instead of an empty table; a list already loaded stays, frozen, under a banner with Details.
- What's new after an update, whatever way it came: what the releases since your last version bring, with links to the screens; the notes of every release are in Settings → About.

### Desktop and Server CE — added

- The Affinity action (Shift+Alt+A) for Deployments, StatefulSets, DaemonSets and CronJobs: node selector, node and pod affinity and tolerations in one dialog, with how many nodes the pods can run on, applied as one patch after a dry run.
- Logs, Exec, YAML and Edit are one button each on the resource toolbar, for the full screen or the panel; the button keeps your choice.

### Desktop — fixed

- Azure kubelogin's sign-in mode is read however the flag is written (`--login X`, `-l X`), so such clusters no longer wait for a click or skip their sign-in.
- After a page reload the previous page's data streams stop within seconds instead of five minutes.
- GKE: a step to clear the sign-in plugin's token cache, which kept a dead token after a new `gcloud auth login`.

### Desktop and Server CE — fixed

- A Service's endpoints follow an EndpointSlice moved to another Service.

### Server CE — added

- A guide for installing with Traefik instead of Envoy Gateway, and what any other Gateway API controller must do (`deploy/docs/traefik.md`).

### Server CE — changed

- With Envoy Gateway, the chart needs version 1.9 or later (1.10 recommended): upgrade an older one first, CRDs included (installation guide, "Upgrades").
- The chart needs Kubernetes 1.33 or later (was 1.29), the oldest a supported Envoy Gateway line runs on.
- Request headers whose name has an underscore are dropped by the internal Envoy with any controller, and by the UI listener's ClientTrafficPolicy with Envoy Gateway (whose default refuses the whole request): a caller's `x_auth_request_*` can no longer be read as the sign-in's `x-auth-request-*` by a server that treats `_` and `-` alike.
- The HTTP/2 keepalive toward browsers is set in the UI listener's ClientTrafficPolicy (30 s interval, 29 s timeout) instead of an EnvoyPatchPolicy: Envoy Gateway needs no extension APIs turned on. With plain `--reuse-values` the upgrade stops on `gateway.envoyGateway.clientKeepalive.timeout`: use the values file or `--reset-then-reuse-values`.
- The chart now renders that ClientTrafficPolicy while either the keepalive or the HTTP/2 windows are on. If you turned `flowControl` off to use a ClientTrafficPolicy of your own on the UI listener, also set `clientKeepalive.enabled: false` and add `http2.connectionKeepalive` to your policy.
- The proxy Service's `loadBalancerSourceRanges` are checked at install (at most 64 CIDRs), as Envoy Gateway 1.10 checks them.

## [0.14.2] - 2026-12-05

### Desktop — added

- A Kubeconfig page (Reports → Kubeconfig; Settings → Kubeconfig → View contexts): the users, contexts and clusters of the selected kubeconfig files in three linked columns, grouped by user, cluster or file, with what each file overrides and what is wrong — missing clusters or users, expired certificates, exec plugins not found, settings kubectl refuses. No credential is shown.
- The Kubeconfig page now edits the files: rename a context, set its namespace (from the cluster's own list when it is connected), point it at another cluster or user of the same file, make it current, add a context to a cluster, and delete a selection (Cmd/Ctrl-click for several) with what depends on it, keeping what other contexts still use. Comments and formatting stay, each edit can be undone, and backups of the last 20 are kept (Settings → Kubeconfig). Clicking a file's badge shows only that file's entries.

### Desktop — changed

- The settings folder is now `VorPilot`, the same name as the log folder (macOS `~/Library/Application Support/VorPilot`, Windows `%APPDATA%\VorPilot`, Linux `~/.config/VorPilot`); the log files are `vorpilot.log`, `vorpilot-error.log` and `vorpilot-frontend.log`. The old `vorp` folder is not read: after the update the app starts once with default settings — select the kubeconfig files and add your chart sources again. The old folder can be deleted.

### Desktop — fixed

- A kubeconfig that does not load is reported by what is wrong with it (for example, a user defined twice) instead of client-go's message, which quoted the file's credentials.
- Desktop opens when a selected kubeconfig file does not load: the home page says which file and what is wrong, and the clusters appear once the file is fixed, without a restart.

### Desktop and Server CE — security

- A kubeconfig that does not load, for example one with a user defined twice, no longer puts the file's credentials into logs or into a cluster's error message. A proxy-url that kubectl would refuse no longer shows its password there either.

## [0.14.1] - 2026-12-03

### Server CE — changed

- The chart's README is the install guide; minor documentation fixes.

## [0.14.0] - 2026-12-03

### Desktop and Server CE — fixed

- A number of minor bugs.

## [0.13.1] - 2026-11-30

### Desktop — changed

- The Desktop app is released on GitHub, in the releases of vortilis/vorpilot, together with Server CE, and updates itself from there. The newest build of each platform downloads from a link without a version in it (see the README); builds of 0.9.0 and earlier do not update to it by themselves and are reinstalled once.
- What's new after an update lists the Desktop app's changes only.

## [0.13.0] - 2026-11-30

### Server CE — added

- Each release lists the chart in the Helm chart repository at https://vortilis.github.io/charts (`helm repo add vorpilot https://vortilis.github.io/charts`), next to the OCI chart, and carries the cluster scripts (`add-clusters.sh`, `remove-clusters.sh`) as release files.
- A demonstration on one machine: `docker compose -f deploy/demo/compose.yaml up -d` starts a small cluster with sample workloads, an identity provider with two users (Dex and glauth) and Server CE in front of them at https://localhost:8443.

### Server CE — changed

- The images carry the standard OCI labels of their source, licence and title.

### Desktop — changed

- Updates are verified with the public releases' key, whichever public repository the build checks; the update check reads up to 100 releases, so Server-only releases in between no longer hide a newer Desktop release.
- Debug builds write their logs to the platform's place for a user's logs: `~/Library/Logs/VorPilot` on macOS, `%LOCALAPPDATA%\VorPilot\logs` on Windows, `$XDG_STATE_HOME/VorPilot/logs` on Linux.

### Desktop — fixed

- Building the Desktop app on Linux uses WebKitGTK 4.1 (the `webkit2_41` tag), and a failed toolchain install stops the build instead of building with another Go.

### Desktop and Server CE — added

- Helm release page: a README tab with the chart's README.md as Helm stored it with the shown revision, when the chart has one.

### Desktop and Server CE — changed

- VorPilot's open core is licensed under the Apache License 2.0.
- The Helm releases table shows at once, however many releases the cluster has: names, namespaces, statuses and revisions first, then the chart and app versions of each as its record is read, the rows under the current filter first. The chart update check runs once all rows are read.
- The Helm releases report follows the namespace chosen in the sidebar, and opens at it: only that namespace's releases are listed and read, so a cluster with thousands of releases stays fast. The report's own namespace picker lists the namespaces that hold releases, with how many, and changes the same namespace. A namespace whose Secrets you may not read says so and offers every namespace instead.
- The event watcher no longer writes a log line for every event it receives.

## [0.12.1] - 2026-11-29

### Desktop and Server CE — fixed

- A resource table offers Create only for kinds people create: no longer for Nodes, Events, Leases, ControllerRevisions, CSINodes, VolumeAttachments, IPAddresses and ResourceSlices, whose objects the cluster creates itself.

## [0.12.0] - 2026-11-29

### Server CE — added

- `imagePullSecrets` in the chart: every pod pulls its images with the Secrets it names, the Envoy Gateway proxy included — for images in a private registry or mirror.
- `SCOUT_BULK_ACTION_WORKERS`, `SCOUT_BULK_ACTION_QPS` and `SCOUT_BULK_ACTION_BURST` (4, 30 and 60 by default) bound a bulk action against its cluster: how many resources of one namespace and kind change at once, and the Kubernetes API requests per second it may send. The web UI runs up to three namespaces or kinds of a selection at a time.

### Desktop — added

- Several kubeconfig files at once: Settings → Kubeconfig selects any number of them, merged the way kubectl merges a `KUBECONFIG` list, in the order they were picked; a cluster's terminal gets the same merged kubeconfig. Names that more than one selected file defines (a context, cluster or user) are listed before Apply, with the file whose definition is used. The one file selected in an earlier version stays selected.

### Desktop — changed

- A cluster that refuses the connection shows what its server says about it in a Kubernetes `Warning` header — for example a hub asking to renew kubectl access — not only the generic "provide credentials".

### Desktop — fixed

- A file browser download that ran longer than 12 minutes was stopped without a word and its progress dialog never closed.

### Desktop and Server CE — added

- File browser: a download or upload in progress can be cancelled from its progress dialog; the rest of a batch is not started. A cancelled upload may leave an incomplete file in the container.
- Suspend and Resume for Deployments, StatefulSets, ReplicaSets and DaemonSets (Shift+P and Shift+Alt+P, toolbar, context menu, one or a selection): Suspend scales each workload to 0 and records its replica count — a DaemonSet's pods leave every node and its node selector is recorded — and Resume brings each back to its own count. Resume asks for the replicas of workloads at 0 with nothing recorded and leaves running ones as they are. Suspending workloads in a protected namespace such as kube-system asks with a warning. A ReplicaSet a Deployment controls is suspended through its Deployment.

### Desktop and Server CE — changed

- Namespace Suspend and Resume run on the same Scout actions as the bulk actions, a few at a time — about as fast as a bulk scale — and share their records with workload Suspend and Resume: either Resume brings back a workload either Suspend stopped, and Resume namespace brings back everything suspended in the namespace, CronJobs suspended with the CronJob action included. Workloads started meanwhile are left as they are.
- Namespace Suspend no longer deletes HPAs: an HPA does not scale a workload at 0 and works again once it is resumed. HPAs a namespace Suspend of an earlier version deleted are not restored — resume such namespaces before updating. An HPA with `minReplicas: 0` (HPAScaleToZero) or a KEDA scaler can start a suspended workload by itself.
- A scale up of a suspended workload drops its recorded count, so a later Resume does not bring back the old one.

### Desktop and Server CE — fixed

- File browser: a download that receives no data for 60 seconds fails as stalled instead of waiting forever.
- Bulk actions on many resources (scale, restart, image, env, label, delete) start at once: the first result shows right away instead of after a silent pause (about 40 s for 200 Deployments), and they run a few at a time, so 200 Deployments scale in about 11 s instead of two minutes. A resource that no longer exists fails on its own row; an unreachable cluster or a rejected sign-in stops the action with its reason.
- The progress dialog of a bulk action shows how many resources are done and failed and, on a long run, about how long is left, and keeps the running one in view. Cancel stops the action — restart included — and the dialog shows what was done, what failed and what never started; while it runs, the close button is Cancel and a click outside the dialog does nothing.
- Same-named resources in different namespaces or of different kinds each keep their own row in a progress dialog, Namespace Suspend and Resume included; before, the second one stayed pending and the dialog never completed.
- Install chart: the chart's README is highlighted as Markdown, its YAML examples as YAML; before, it showed as plain text.
- Job retrigger and CronJob trigger, suspend and resume on several objects run under the bulk progress dialog with Cancel, like the other bulk actions, and are no longer cut off after 30 seconds. On Desktop, objects of several namespaces no longer mix up their results.
- Namespace Suspend and Resume can be cancelled: the run stops where it is, what was done stays done, and the namespace stays marked so it can go on. A Suspend that suspended nothing is undone (mark and GitOps), and GitOps comes back on only once the namespace is resumed in full.
- A restart, image or env change whose every target failed is reported the same in Desktop and Server CE, each failed workload with its reason.

### Desktop and Server CE — security

- The code editors (YAML, Helm values and manifests, comparisons) run on Monaco 0.58 (was 0.55.1). The copy of DOMPurify it bundles to sanitize the markdown it renders (hovers, editor messages) is now 3.4.17, without the published advisories of the older one.

## [0.11.0] - 2026-11-26

### Desktop and Server CE — added

- Helm releases: a report of every release with its status, chart and app version, and the newer chart version a source holds; a release page with the failure reason (failing pods, hook events and logs), history with diffs, values, subcharts, manifest and resources.
- Helm operations, each previewed with your permissions (every object and hook dry-run) and shown as the equivalent `helm` command: rollback, redeploy, uninstall (optionally keeping the history), new values (rendered in full when the subcharts can be fetched, the parent chart alone otherwise) and upgrade to another chart version.
- Install chart: find a chart in the chart sources (grouped by source), pick a version, override values next to the chart's defaults and README, then preview it with your permissions — the release name, every object and hook, new CRDs and namespaces — before installing it as a new release. Desktop also takes a chart's `oci://` address.
- Chart sources. Server CE reads the repositories and registries in `scout.helmSources`: private ones take a credentials Secret, in-cluster ones `allowInternal`; with no list it makes no outbound chart request. Desktop reads your Helm repositories and its own list in Settings, OCI registries included, with passwords in the system keychain. A source is tried before it is saved.
- Artifact Hub: with `scout.artifactHub.enabled` (Server CE) the search also covers the public catalog, and a chart it lists installs from the repository the catalog names, at public addresses only and never with credentials. Desktop has it on.

## [0.10.1] - 2026-11-25

### Server CE — added

- Metrics for monitoring: requests, Kubernetes API calls and size per cluster, open subscriptions and cache per cluster; every metric carries a `role` label.
- Access log: one line per request with the call, cluster and result (`SCOUT_ACCESS_LOG`, on by default).

### Server CE — changed

- The metric label `cluster` is now `target_cluster`.

## [0.10.0] - 2026-11-25

### Desktop and Server CE — added

- Compare two resources, also across clusters (right-click a row: "Compare the 2 selected" or "Compare with…").
- Copy rows as CSV and export them to CSV or JSON: the selected rows or every filtered row across all pages, with every column.
- Action dialogs show the same operation as a `kubectl` command, with a Copy button.

### Desktop and Server CE — fixed

- Labels and Set env: an entry removed and added again under the same name is now set, not removed.

## [0.9.1] - 2026-11-24

### Server CE — security

- oauth2-proxy v7.15.6 (was v7.7.1, which has published authentication bypasses). The chart's flags pass its configuration check unchanged. A plain `helm upgrade --reuse-values` keeps the old image: upgrade with your values file or `--reset-then-reuse-values`, and update the tag if your values pin it.

### Server CE — changed

- Envoy `distroless-v1.39.6` (was v1.37.2), running as uid 65532: the image has no shell, so debug its pods with `kubectl debug -it <envoy-pod> --image=busybox --target=envoy` instead of `kubectl exec`. Upgrade with your values file (`-f values.yaml`) or `--reset-then-reuse-values` (Helm 3.14+): plain `--reuse-values` keeps the previous chart's defaults, the old Envoy image among them.

## [0.9.0] - 2026-11-23

### Server CE — changed

- From this version on, each release's notes are kept in this changelog.
