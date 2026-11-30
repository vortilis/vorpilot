/**
 * types.ts — what an extension may add to the app.
 *
 * The open core runs as Desktop (Wails) or as Server CE (a browser behind an
 * OIDC perimeter) on its own. An extension is one object handed to the core at
 * startup (extensions/registry.ts); every field is optional, and the core works
 * the same with none of them. The core reads the fields at fixed points and
 * never imports the code that provides them.
 *
 * Contract for an extension module: it must not create Pinia stores (or call
 * anything that does) while it is evaluated — it is installed before Pinia
 * exists and before the router is installed into the app. Stores are used from
 * inside the functions and components it hands over, which run later.
 */
import type { Component } from 'vue'
import type { RouteRecordRaw } from 'vue-router'
import type { Interceptor, Transport } from '@connectrpc/connect'
import type { ClusterStatusReason, ScoutClientAdapter } from '@/services/adapters/types'
import type { PortForwardCreateResult } from '@/services/adapters/types-core'
import type { useClustersStore } from '@/stores/clustersStore'

/** Tone of the edition label in the sidebar footer. */
export type FooterTone = 'muted' | 'warning' | 'error'

/**
 * What the deployment offers, as useAppEdition reads it in a browser (the
 * Wails binary is Desktop whatever a source says). Capabilities, not names:
 * which deployment it is, and what follows from that, is the source's own.
 * Read inside computed refs, so a source backed by reactive state is reactive.
 */
export interface EditionFacts {
  /**
   * The deployment is known. Until it is, nothing below but `oidc` is read:
   * no edition label, no port-forward, no user block — so a cold start
   * flashes none of them.
   */
  known: boolean
  /** The edition in the sidebar footer ("VorPilot {label} · v…"); '' for none. */
  label: string
  /**
   * Port-forward is offered (Scout serves it). Only Server CE runs without it:
   * the core's notice on the Port Forwards page, shown where this is false,
   * names Server CE.
   */
  portForward: boolean
  /** The user block (NavUser) replaces the compact one. */
  userBlock: boolean
  /** An OIDC perimeter fronts the app, so Sign out leads somewhere. */
  oidc: boolean
  /** Replaces `label` in the sidebar footer, with its tone (e.g. a countdown). */
  footerLabel?: { text: string; tone: FooterTone } | null
}

/**
 * Read by useAppEdition inside a computed, again on every recompute: it may
 * return a fresh object each time, and is reactive through what it reads.
 */
export type EditionSource = () => EditionFacts

/**
 * Who uses the app (useIdentity). Read inside computed refs, so a source backed
 * by reactive state is reactive. The core alone is one anonymous administrator:
 * `{perUser: false, user: '', groups: [], isAdmin: true, known: true}`.
 */
export interface IdentityFacts {
  /**
   * People are told apart, so per-person browser data is keyed by user and the
   * shared key is never used. Known from the deployment, before the user is;
   * null while not known yet (nothing per person is read or written then).
   */
  perUser: boolean | null
  /** The signed-in user; '' while not named (and for an anonymous person). */
  user: string
  /** The user's groups, as shown in the user menu. */
  groups: readonly string[]
  /**
   * A short line the user menu shows under the groups, saying where they come
   * from when that is worth knowing; absent or empty for none.
   */
  groupsNote?: string
  /** Administers the deployment; null while not known. Admin-only UI hides on false. */
  isAdmin: boolean | null
  /**
   * The server answered who the user is, successfully or not. Until then
   * isAdmin may be a stand-in, so UI that must not even flash for a
   * non-administrator waits for this. Meaningful only where perUser is true:
   * an anonymous person has nothing to wait for, whatever a source says here.
   */
  known: boolean
}

/** Read by useIdentity inside a computed, again on every recompute. */
export type IdentitySource = () => IdentityFacts

/** What App.vue hands to an extension's setup. */
export interface AppContext {
  scoutClient: ScoutClientAdapter
  clustersStore: ReturnType<typeof useClustersStore>
}

/**
 * Remote port-forward: a session Scout created for a local helper the
 * extension knows how to reach. The core keeps the sessions' states
 * (the open proto's `mode` and `remoteState`) and calls these at fixed points;
 * how a session is handed over, and everything said about the helper, is the
 * extension's.
 */
export interface PortForwardHelper {
  /** A remote session was just created; the result carries what hands it over. */
  remoteCreated(result: Extract<PortForwardCreateResult, { mode: 'remote' }>, targetPort: number): void
  /**
   * The session can no longer be handed over: the helper attached, it is
   * closing or closed, it was removed, or Scout no longer lists it. Called
   * again on every poll that still finds it so, and for embedded or unknown
   * sessions too: it must be idempotent and ignore what it does not know.
   */
  sessionSettled(sessionId: string): void
  /** The port-forward store stops (app unmount): forget every session. */
  dispose(): void
  /** Body of the port-forward dialog once a remote session exists. Props: `session` (PortForwardSession), `clusterId`. */
  dialogPanel?: Component
  /** Content of the sessions page on a server, where the helper owns the sessions. */
  sessionsPanel?: Component
  /** Action in the sessions page header on a server. */
  headerAction?: Component
}

/**
 * Remote clusters (CLUSTER_PROVIDER_REMOTE): clusters an extension serves outside the
 * kubeconfig. The core projects their status (lib/remoteClusterStatus.ts) and
 * shows neutral texts without an extension; the words for how they are
 * connected, and when one may join the live list late, are the extension's.
 * The core reads them at each use and never caches them; to follow one of
 * the extension's stores, provide a getter.
 */
export interface RemoteClusters {
  /** Subtitle of the selected remote cluster while it reports no version. */
  connectedLabel?: string
  /** Short labels of the health reasons of a remote cluster's status. */
  reasonLabels?: Partial<Record<ClusterStatusReason, string>>
  /** Tooltip of an inactive registration's chip, by phase. */
  phaseHints?: Partial<Record<'pending' | 'revoked' | 'error', string>>
  /** Tooltip of a DEGRADED remote cluster in the cluster switcher. */
  degradedHint?: string
  /** Tooltip of a healthy remote cluster that misses some serving replicas. */
  replicasHint?: string
  /** The note of a partial replica loss, e.g. "2/3 replicas". */
  replicasNote?(connected: number, expected: number): string
  /**
   * Whether a cluster id the live list does not hold may still join it
   * (served after the kubeconfig clusters, e.g. after a restart): a route to
   * it then waits the long grace before it is left. Without it every such id
   * waits the short one.
   */
  mayJoinLate?(clusterId: string): boolean
}

export interface FrontendExtension {
  /** What the deployment offers; without it a browser is Server CE. */
  edition?: EditionSource
  /** Who uses the app; without it one anonymous administrator (useIdentity). */
  identity?: IdentitySource
  /** Routes under the app layout (named 'app'). Added before the first navigation. */
  routes?: RouteRecordRaw[]
  /** Items of the user menu (NavUser), each rendering its own DropdownMenuItem or nothing. */
  userMenu?: Component[]
  /** Items of the cluster switcher's footer. Prop: `close` (closes the switcher). */
  clusterSwitcherActions?: Component[]
  /** Sections of the Settings page, placed before Label columns; each renders nothing where it does not apply. */
  settingsSections?: Component[]
  /** Rendered by App.vue at the end of its tree, in this order. */
  appOverlays?: Component[]
  /**
   * In-flow banners at the top of the main area (AppLayout, above the header),
   * in this order; each renders nothing where it does not apply.
   */
  layoutBanners?: Component[]
  /**
   * Called in App.vue's setup: may register watchers and lifecycle hooks there.
   * Its onMounted runs before App's own, which awaits its first network work;
   * its onUnmounted before App's cleanup.
   */
  appSetup?: (ctx: AppContext) => void
  /** Runs before Sign out redirects away (e.g. forget what must not outlive the session). */
  beforeSignOut?: () => void
  /** Members added to the gRPC-Web adapter, built over its transport; `baseUrl` is the origin the adapter talks to. */
  adapterParts?: (transport: Transport, baseUrl: string) => Partial<ScoutClientAdapter>
  /**
   * Interceptors placed after the core's auth interceptor, in order (the last
   * is closest to the transport); called once per adapter, so state they keep
   * lives with it.
   */
  transportInterceptors?: () => Interceptor[]
  /** Remote port-forward; without it there is none (the gRPC-Web adapter creates no remote session). */
  portForward?: PortForwardHelper
  /** Words for remote clusters and when one may join late; without it, neutral texts. */
  remoteClusters?: RemoteClusters
  /**
   * Where an administrator of the deployment sees its settings (the Scout
   * variables a hint names), linked from the hints shown to an administrator
   * (useHubAdmin); without it they name the variable and link nowhere.
   */
  hubSettingsLink?: { to: string; label: string }
}
