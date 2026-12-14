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
