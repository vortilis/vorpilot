/**
 * releases.ts — what the Desktop's What's new tells about each release:
 * written by hand at release time from the version's CHANGELOG, not parsed
 * from it (the CHANGELOG is the engineering record).
 *
 * Rules:
 * - a notice: a change the user must act on or that breaks a habit (data
 *   moved, settings reset, a feature removed, requirements raised);
 * - a highlight: a new capability or a visibly changed feature worth trying,
 *   best with a screen or an action to go to; at most three per release;
 * - also: fixes and small improvements a user may notice, one line each;
 * - nothing internal (refactoring, tests, build) and nothing Server-only.
 * A release with nothing to tell has no entry. Newest first.
 *
 * Icons are not chosen per item: a highlight with a screen gets the screen's
 * icon (lib/appScreens.ts), one with an action the action's icon and shortcut
 * (hotkey registry); only an item with neither names one from WHATS_NEW_ICONS.
 */
import type { AppScreenId } from '@/lib/appScreens'
import type { WhatsNewIconName } from './icons'

export interface ReleaseItem {
  /** A notice comes first, in the warning tone, and is never cut. */
  notice?: true
  title: string
  /** One or two sentences. */
  text: string
  /** The screen it leads to: its icon and an "Open …" link. */
  screen?: AppScreenId
  /** An action of the hotkey registry: its icon and shortcut. */
  action?: string
  /** For an item with neither a screen nor an action. */
  icon?: WhatsNewIconName
}

export interface ReleaseEntry {
  /** X.Y.Z, the release's tag without the v. */
  version: string
  items: ReleaseItem[]
  /** One line each. */
  also: string[]
}

export const RELEASES: readonly ReleaseEntry[] = [
  {
    version: '0.19.0',
    items: [
      {
        notice: true,
        title: 'Deploy Manifest removes the fields you delete',
        text: 'Delete a field from a manifest and deploy it again, and the field goes from the object in the cluster too, as with kubectl apply. The dialog lists such fields before anything is written.',
      },
      {
        title: 'Node groups',
        text: 'CPU and memory of your node pools over time: allocatable, requested and used. Group nodes by any labels your metrics have. On AWS, Azure and Google Cloud it also estimates what each group costs.',
        screen: 'cluster-dashboard',
      },
      {
        title: 'Debug containers',
        text: 'Add a container with your tools to a running pod and work in its terminal, even when the application\'s image has no shell. It ends by itself after the time you choose.',
        action: 'action.debug',
      },
      {
        title: 'Network policies and the Gateway API in Topology',
        text: 'See who network policies let in to each Service, and follow gateways and routes to the pods behind them.',
        icon: 'Sparkles',
      },
    ],
    also: [
      'Click any usage chart to see it large',
      'Logs no longer lose or repeat lines after a restart, a lost connection or sleep',
      'Windows: the app is in the list of installed apps and can be uninstalled there',
    ],
  },
  {
    version: '0.18.0',
    items: [
      {
        title: 'Permissions report',
        text: 'It loads in seconds on clusters with many namespaces and shows cluster-wide permissions apart from each namespace\'s own. The Aggregated view is gone.',
        screen: 'permissions',
      },
    ],
    also: [],
  },
  {
    version: '0.17.1',
    items: [
      {
        notice: true,
        title: 'Cluster Dashboard',
        text: 'Cluster Health is now Cluster Dashboard. The reports sit at the bottom of the sidebar, always in reach, so pinning them is gone.',
        screen: 'cluster-dashboard',
      },
      {
        title: 'Usage history as bars',
        text: 'CPU, memory and disk history draw bars, each the peak of its interval.',
        icon: 'Sparkles',
      },
    ],
    also: [
      'The Helm upgrade preview no longer refuses a release whose new chart replaces a field',
    ],
  },
  {
    version: '0.17.0',
    items: [
      {
        title: 'More create pages',
        text: 'Namespaces with Pod Security levels and default network policies, ServiceAccounts, StorageClasses, ResourceQuotas and LimitRanges.',
        icon: 'FilePlus2',
      },
      {
        title: 'Warnings from the API server',
        text: 'Deploy, save and create show what the API server warns about, such as a deprecated API. A create that draws warnings waits for Create anyway.',
        icon: 'Sparkles',
      },
      {
        title: 'A running Helm operation',
        text: 'A release\'s page shows an operation that is still running as progress; rollback and uninstall wait until it ends.',
        screen: 'helm-releases',
      },
    ],
    also: [
      'Exec plugins are not launched in the background while a cluster\'s API server does not answer',
    ],
  },
  {
    version: '0.16.0',
    items: [
      {
        title: 'Create from a form',
        text: 'Create opens a page for the kind: workloads with their containers, Services and Ingresses, ConfigMaps and Secrets, storage, autoscalers, policies and RBAC, any other kind from its schema. Preview the manifest before you create.',
        icon: 'FilePlus2',
      },
      {
        title: 'Add clusters from your cloud',
        text: 'Find the GKE and EKS clusters your gcloud and aws sign-ins can see, add them to your kubeconfig and keep them in sync.',
        screen: 'kubeconfig',
      },
      {
        title: 'Map a Helm release off removed APIs',
        text: 'A release whose records use APIs the cluster no longer serves can be mapped to served ones, as helm mapkubeapis does.',
        screen: 'helm-releases',
      },
    ],
    also: [
      'Helm dialogs list what an operation deletes and what goes with it',
      'Upgrade tab: webhooks, APIs and conversions whose backend runs but serves nothing',
      'A cluster\'s page signs in through its cloud\'s CLI when the session has expired',
      'The login shell is read once at start; a slow startup file is named in a banner',
    ],
  },
  {
    version: '0.15.0',
    items: [
      {
        title: 'Check a Kubernetes upgrade before you start it',
        text: 'Cluster Health → Upgrade shows what each minor version step would break: removed APIs and who still uses them, node and add-on versions, drain blockers and third-party components. Export the report as Markdown.',
        icon: 'CircleArrowUp',
      },
      {
        title: 'Actions on the detail page',
        text: 'A resource\'s page shows the same action toolbar as its table instead of an Actions menu.',
        icon: 'SquareSplitHorizontal',
      },
    ],
    also: [
      'Deploy reads manifests as kubectl does: Lists, flow YAML and --- separators',
      'A drilldown no longer shows every pod for a moment',
      'Logs: a cluster that rejected its credentials stops with Retry; a reopened stream keeps its time range',
      'Closing a terminal ends its shell in the container',
      'A client certificate renewed on disk is picked up without a restart',
    ],
  },
  {
    version: '0.14.3',
    items: [
      {
        title: 'All your clusters on one page',
        text: 'Reports → Clusters shows every cluster with its state, provider and version. A cluster that does not answer opens a page with the cause and the commands that fix it.',
        screen: 'clusters',
      },
      {
        title: 'Choose where pods run',
        text: 'The Affinity action edits the node selector, node and pod affinity and tolerations of a workload, and tells how many nodes its pods can run on before you apply.',
        action: 'action.affinity',
      },
      {
        title: 'One button for each pair of views',
        text: 'Logs, Exec, YAML and Edit sit on the toolbar as one button each, for the full screen or the panel; the button remembers your choice.',
        icon: 'SquareSplitHorizontal',
      },
    ],
    also: [
      'Azure kubelogin sign-in modes are recognised however the flag is written',
      'GKE: a step to clear the sign-in plugin\'s token cache when a new sign-in is still rejected',
      'A Service\'s endpoints follow an EndpointSlice moved to another Service',
      'After a reload, the previous page stops its data streams within seconds',
    ],
  },
  {
    version: '0.14.2',
    items: [
      {
        notice: true,
        title: 'Settings moved to a new folder',
        text: 'The app keeps its settings in the VorPilot folder now. Select your kubeconfig files and add your chart sources once more.',
        screen: 'settings',
      },
      {
        title: 'Kubeconfig page',
        text: 'The users, contexts and clusters of your kubeconfig files side by side, with what is wrong in them. Rename contexts, set namespaces and delete entries; every edit can be undone.',
        screen: 'kubeconfig',
      },
    ],
    also: [
      'The app opens when a kubeconfig file does not load, and says what is wrong in it',
      'Credentials of a broken kubeconfig no longer reach logs or error messages',
    ],
  },
]
