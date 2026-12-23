/**
 * Router configuration
 *
 * URL Structure:
 * - / → Home (no cluster context)
 * - /kubeconfig → the kubeconfig files' contexts, clusters and users (Desktop)
 * - /kubeconfig/cloud?step=X → add clusters from a cloud through its CLI (Desktop)
 * - /clusters → every cluster as a card (Desktop)
 * - /clusters/:context → one cluster's page; does not select the cluster (Desktop)
 * - /c/:cluster/:resourceType → Resource list view (all namespaces)
 * - /c/:cluster/:resourceType?ns=X → Resource list view (specific namespace)
 * - /c/:cluster/:resourceType/:name?ns=X → Resource detail view (ns required for namespaced)
 *
 * Resource Type Resolution:
 * - All routes use params.resourceType (dynamic)
 * - useRouteContext() extracts resourceType from params
 * - getViewConfig() provides label/icon for any resource type
 *
 * Desktop restart:
 * - Wails app restart loses URL, so route is saved/restored via localStorage
 * - See usePlatform.ts for save logic, router.isReady() for restore
 *
 * Legacy routes (backward compatibility, off Desktop):
 * - /clusters → redirects to /
 * - /clusters/:id → redirects to the cluster's default view
 */
import { createRouter, createWebHashHistory, type RouteRecordRaw } from 'vue-router'
import { useContextStore } from '@/stores/contextStore'
import { useRecentViewsStore } from '@/stores/recentViewsStore'
import { isKnownNonAdmin } from '@/composables/useIdentity'
import { useFilterStore } from '@/stores/filterStore'
import { useLabelFilterStore } from '@/stores/labelFilterStore'
import { useFieldFilterStore } from '@/stores/fieldFilterStore'
import { getViewConfig } from '@/config/resourceViewConfig'
import { stripColumnTerms } from '@/lib/filterParser'
import { buildEffectivePath } from '@/lib/parseViewFilters'
import { consumeSavedRoute, isDesktopMode } from '@/composables/usePlatform'
import { CLUSTER_DASHBOARD_TABS } from '@/features/reports/clusterDashboardTabs'
import AppLayout from '@/layouts/AppLayout.vue'
import { trackPreviousRoute } from './previousRoute'

// Augment vue-router's RouteMeta interface to include all keys consumed by
// router code (`isReport`, `isDetail`, `hasBackNav`, …). Partial augmentation replaces the empty default
// in some tsconfigs — declaring all keys here prevents type-check breakage
// at existing read sites.
declare module 'vue-router' {
  interface RouteMeta {
    /** True for views under /reports/ — used by sidebar isReport*Active checks. */
    isReport?: boolean
    /**
     * True for resource-detail views — used by router.afterEach + usePinAction.
     * Without reopenOnIdentity, AppLayout also keys the view on its target
     * (path + ns + container), so a new target remounts it.
     */
    isDetail?: boolean
    /**
     * A detail view whose query is not part of its target (the create page
     * reads ?ns= once, as the namespace to start with): AppLayout keys it on
     * its path alone, so a namespace switch in the sidebar never remounts it.
     */
    queryNotTarget?: boolean
    /**
     * True for views that should respond to Backspace / Escape with
     * router.back() via the global keyboard layer. Consumed by
     * useGlobalKeyboard ('global.back' L99-106, 'global.escape' L143-146),
     * which triggers router.back() when `route.meta.isDetail OR
     * route.meta.hasBackNav` is true. Detail views activate via the
     * isDetail branch and do NOT set hasBackNav. Currently set on:
     * /settings, /compare, /kubeconfig, /kubeconfig/cloud, /clusters,
     * /clusters/:context and the /reports/* routes.
     */
    hasBackNav?: boolean
    /**
     * A data view that remounts when the session's groups change
     * (AppLayout keys it on dataViewEpoch), so it reopens its streams under the
     * new groups. Never set on views holding a shell, a stream with its own
     * identity handling or unsaved edits (exec, logs, yaml, files, deploy):
     * those are keyed on their target instead (routeViewKey).
     */
    reopenOnIdentity?: boolean
    /**
     * A cluster report that shows the cluster page's body instead of itself
     * while its cluster does not serve (Desktop; AppLayout). Never on views
     * holding a session or edits (exec, logs, yaml, files, deploy, detail) nor
     * on Port Forwards (its sessions live in Scout, not in the cluster).
     */
    unavailableBody?: boolean
  }
}

// Lazy-loaded views
const HomeView = () => import('@/features/clusters/ClusterPlaceholder.vue')
const ResourceView = () => import('@/features/resources/ResourceView.vue')
const ResourceDetailPage = () => import('@/features/resources/ResourceDetailPage.vue')
const SettingsPage = () => import('@/features/settings/SettingsPage.vue')

/**
 * Name of the app layout route: an extension's routes go under it
 * (extensions/types.ts routes; main.ts adds them before the first navigation).
 */
export const APP_LAYOUT_ROUTE = 'app'

/**
 * A cluster's default view: Cluster Dashboard, or pods for a known non-admin
 * (the dashboard is admin-only). Where /c/:cluster, its /overview, the legacy
 * /clusters/:id (kept off Desktop) and an unknown report lead.
 */
function clusterDefaultPath(clusterId: string): string {
  const cluster = encodeURIComponent(clusterId)
  return isKnownNonAdmin() ? `/c/${cluster}/pods` : `/c/${cluster}/reports/cluster-dashboard`
}

const routes: RouteRecordRaw[] = [
  {
    path: '/',
    name: APP_LAYOUT_ROUTE,
    component: AppLayout,
    children: [
      // Home (no cluster context)
      {
        path: '',
        name: 'home',
        component: HomeView,
      },

      // Settings page
      {
        path: 'settings',
        name: 'settings',
        component: SettingsPage,
        meta: { hasBackNav: true },
      },

      // Compare two resources: outside /c/:cluster, the sides may sit in two
      // clusters (the query names both, lib/resourceCompare.ts).
      {
        path: 'compare',
        name: 'compare',
        component: () => import('@/features/compare/CompareView.vue'),
        // Left with either cluster and re-read on a changed identity
        // (useCatalogMembership names both sides).
        meta: { hasBackNav: true, reopenOnIdentity: true },
      },

      // Kubeconfig page (Desktop): every context of the kubeconfig files, so not
      // under /c/:cluster — it opens with no cluster selected (all contexts broken
      // included) and stays when a context it shows goes away. A browser (the
      // Server) has no kubeconfig of its own: there it goes home.
      {
        path: 'kubeconfig',
        name: 'kubeconfig',
        component: () => import('@/features/kubeconfig/KubeconfigView.vue'),
        meta: { hasBackNav: true },
        beforeEnter: () => (isDesktopMode() ? undefined : '/'),
      },

      // Add from cloud (Desktop): the cloud CLIs on this machine list clusters
      // and write their entries into a kubeconfig file. Its step is in the
      // query (?step=); ?mode=sync syncs what it wrote. Off Desktop there are
      // no such CLIs: it goes home.
      {
        path: 'kubeconfig/cloud',
        name: 'kubeconfig-cloud',
        component: () => import('@/features/cloud/CloudPage.vue'),
        meta: { hasBackNav: true },
        beforeEnter: () => (isDesktopMode() ? undefined : '/'),
      },

      // Cluster-scoped routes
      {
        path: 'c/:cluster',
        children: [
          // Default redirect: admin -> cluster-dashboard, non-admin -> pods
          {
            path: '',
            redirect: (to) => clusterDefaultPath(to.params.cluster as string),
          },

          // Overview redirects to the cluster dashboard (or pods for non-admin)
          {
            path: 'overview',
            redirect: (to) => clusterDefaultPath(to.params.cluster as string),
          },

          // YAML view (MUST be before :resourceType/:name)
          // Matches: /c/:cluster/:resourceType/:name/yaml
          {
            path: ':resourceType/:name/yaml',
            name: 'yaml',
            component: () => import('@/features/resources/views/YamlView.vue'),
            meta: { isDetail: true },
          },

          // Logs view (MUST be before :resourceType/:name)
          // Matches: /c/:cluster/:resourceType/:name/logs
          {
            path: ':resourceType/:name/logs',
            name: 'logs',
            component: () => import('@/features/resources/views/LogsView.vue'),
            meta: { isDetail: true },
          },

          // Exec view (MUST be before :resourceType/:name)
          // Matches: /c/:cluster/:resourceType/:name/exec?ns=X&container=Y
          {
            path: ':resourceType/:name/exec',
            name: 'exec',
            component: () => import('@/features/resources/views/ExecView.vue'),
            meta: { isDetail: true },
          },

          // Files view (MUST be before :resourceType/:name)
          // Matches: /c/:cluster/:resourceType/:name/files?ns=X&container=Y
          {
            path: ':resourceType/:name/files',
            name: 'files',
            component: () => import('@/features/resources/views/FileBrowserView.vue'),
            meta: { isDetail: true },
          },

          // Topology view (MUST be before :resourceType/:name)
          // Matches: /c/:cluster/:resourceType/:name/topology?ns=X
          {
            path: ':resourceType/:name/topology',
            name: 'resource-topology',
            component: () => import('@/features/resources/views/TopologyRouteView.vue'),
            meta: { isDetail: true, reopenOnIdentity: true },
          },

          // All resources view (MUST be before :resourceType/:name)
          // Matches: /c/:cluster/:resourceType/:name/all-resources
          // Scaffold only — the body and the click navigation come later.
          {
            path: ':resourceType/:name/all-resources',
            name: 'resource-all-resources',
            component: () => import('@/features/resources/views/NamespaceAllResourcesView.vue'),
            meta: { isDetail: true, reopenOnIdentity: true },
          },

          // Resource detail view
          // Matches: /c/:cluster/:resourceType/:name
          {
            path: ':resourceType/:name',
            name: 'resource-detail',
            component: ResourceDetailPage,
            meta: { isDetail: true, reopenOnIdentity: true },
          },

          // Reports section (MUST be before :resourceType catch-all)
          // Matches: /c/:cluster/reports/topology
          {
            path: 'reports/topology',
            name: 'topology',
            component: () => import('@/features/reports/TopologyView.vue'),
            meta: { isReport: true, hasBackNav: true, reopenOnIdentity: true, unavailableBody: true },
          },

          // Permissions report
          {
            path: 'reports/permissions',
            name: 'permissions',
            component: () => import('@/features/reports/PermissionsView.vue'),
            meta: { isReport: true, hasBackNav: true, reopenOnIdentity: true, unavailableBody: true },
          },

          // Port Forward Sessions report
          {
            path: 'reports/port-forwards',
            name: 'port-forwards',
            component: () => import('@/features/reports/PortForwardSessionsView.vue'),
            // hasBackNav enables Esc/Backspace via the global keyboard layer.
            // Server CE has no port-forward: the view shows a notice there.
            meta: { isReport: true, hasBackNav: true, reopenOnIdentity: true },
          },

          // Helm releases report and a release's page (its operations included, every deployment).
          // The report's namespace is the app's ?ns= (none: every namespace), which the sidebar's
          // namespace selector and the report's picker both set: only that namespace's releases
          // are listed and read.
          {
            path: 'reports/helm-releases',
            name: 'helm-releases',
            component: () => import('@/features/reports/HelmReleasesView.vue'),
            meta: { isReport: true, hasBackNav: true, reopenOnIdentity: true, unavailableBody: true },
          },
          {
            path: 'reports/helm-releases/:namespace/:release',
            name: 'helm-release',
            component: () => import('@/features/reports/helm/HelmReleasePage.vue'),
            meta: { isReport: true, hasBackNav: true, reopenOnIdentity: true },
          },

          // A report this build does not have — a link to a renamed or removed
          // report, or a tab of an older build reloading its path after an
          // update — opens the cluster's default view instead of the page of a
          // resource kind called "reports" (:resourceType/:name below would
          // take it). Every static report path ranks above it, wherever it
          // is declared here.
          {
            path: 'reports/:pathMatch(.*)*',
            redirect: (to) => clusterDefaultPath(to.params.cluster as string),
          },

          // Cluster Dashboard (admin-gated). Its tabs are child routes
          // (clusterDashboardTabs.ts), so a link opens a tab; the default tab
          // carries the name 'cluster-dashboard'. The children inherit the
          // meta, and the gate runs on entering any of them.
          {
            path: 'reports/cluster-dashboard',
            component: () => import('@/features/reports/ClusterDashboardView.vue'),
            meta: { isReport: true, hasBackNav: true, reopenOnIdentity: true, unavailableBody: true },
            beforeEnter: (to) => {
              if (isKnownNonAdmin()) {
                return `/c/${encodeURIComponent(to.params.cluster as string)}/pods`
              }
              // undefined return = proceed normally
            },
            children: CLUSTER_DASHBOARD_TABS.map((tab) => ({ path: tab.path, name: tab.routeName, component: tab.component })),
          },

          // Create from a form: a kind's own form (createTargets.ts), or the generic page for any other kind.
          // Matches: /c/:cluster/create/:resourceType?ns=<namespace to start with>, the type being the kind's key
          {
            path: 'create/:resourceType',
            name: 'cluster-create',
            component: () => import('@/features/resources/views/CreateView.vue'),
            meta: { isDetail: true, queryNotTarget: true },
          },

          // Deploy manifest view (MUST be before :resourceType catch-all)
          // Matches: /c/:cluster/deploy
          {
            path: 'deploy',
            name: 'cluster-deploy',
            component: () => import('@/features/resources/views/DeployView.vue'),
            meta: { isDetail: true },
          },

          // Resource list view (LAST - catch-all)
          // Matches: /c/:cluster/:resourceType
          {
            path: ':resourceType',
            name: 'resource-list',
            component: ResourceView,
            meta: { reopenOnIdentity: true },
          },
        ],
      },

      // Clusters report and cluster page (Desktop): every context of the
      // kubeconfig, so not under /c/:cluster — they open with no cluster
      // selected. The page's parameter is `context`, not `cluster`: the page
      // must not select the cluster (afterEach below would) nor subscribe.
      // A browser (the Server) keeps the legacy redirects of these paths.
      {
        path: 'clusters',
        name: 'clusters',
        component: () => import('@/features/clusters/ClustersReportView.vue'),
        meta: { hasBackNav: true },
        beforeEnter: () => (isDesktopMode() ? undefined : '/'),
      },
      {
        path: 'clusters/:context',
        name: 'cluster-page',
        component: () => import('@/features/clusters/ClusterPageView.vue'),
        meta: { hasBackNav: true },
        beforeEnter: (to) => (isDesktopMode() ? undefined : clusterDefaultPath(to.params.context as string)),
      },

      // Anything else goes home: a link to a page this build does not have
      // (e.g. an extension's page, opened on the core alone) must not leave an empty
      // layout. Any real route outranks it, an extension's too.
      { path: ':pathMatch(.*)*', redirect: '/' },
    ],
  },
]

export const router = createRouter({
  // Use hash history for Wails (file:// protocol)
  history: createWebHashHistory(),
  routes,
})

// Where Back really goes, for the create page's Cancel (previousRoute.ts).
trackPreviousRoute(router)

// Carry plain-text filter across sidebar navigation.
// Column terms (status:Running) stripped — they reference resource-specific columns.
router.beforeEach((to) => {
  const isToListView = to.params.resourceType && !to.meta.isDetail
  if (!isToListView) return

  // Consume one-shot carry suppression flag BEFORE other guards.
  // Must be consumed even when to.query.filter exists, otherwise
  // the flag leaks to the next navigation (e.g., sidebar click).
  const filterStore = useFilterStore()
  const carryDisabled = filterStore.consumeCarryDisabled()

  if (to.query.filter || to.query.drilldownFrom) return
  if (carryDisabled) return
  if (!filterStore.text) return

  const carried = stripColumnTerms(filterStore.text)
  if (!carried) return

  return { path: to.path, query: { ...to.query, filter: carried } }
})

// Router hooks for context sync
router.afterEach((to, from) => {
  const cluster = to.params.cluster as string | undefined
  const ns = (to.query.ns as string) || null
  const resourceType = to.params.resourceType as string | undefined

  // Update context store
  if (cluster) {
    const contextStore = useContextStore()
    contextStore.setCluster(cluster)
    // Don't update namespace on detail views - preserve list context for back navigation
    if (!to.meta.isDetail) {
      contextStore.setNamespace(ns)
    }
  }

  // Stamp current text filter into the leaving view's recent entry.
  // filterStore.text still holds the OLD value here (setText happens below).
  // This ensures Recent Views badges reflect the filter that was active when leaving.
  const filterStore = useFilterStore()
  const fromCluster = from.params.cluster as string | undefined
  const fromResourceType = from.params.resourceType as string | undefined
  if (fromCluster && fromResourceType && !from.meta.isDetail) {
    const recentViewsStore = useRecentViewsStore()
    const effectivePath = buildEffectivePath(from.fullPath, filterStore.text)
    recentViewsStore.updateViewPath(from.fullPath, effectivePath)
  }

  // Track recent views (only list views, not detail/home/settings)
  if (cluster && resourceType && !to.meta.isDetail) {
    const config = getViewConfig(resourceType)
    const recentViewsStore = useRecentViewsStore()
    recentViewsStore.addView({
      path: to.fullPath,
      cluster,
      namespace: ns || 'All',
      label: config.label,
      icon: config.icon ?? 'Box',
    })
  }

  // Update filter state
  // Sync filter from URL → filterStore (single source of truth for persistence).
  // On navigation: URL ?filter param drives filterStore state.
  // Sidebar switch (no ?filter) → clears filter. Back from drilldown/detail → restores filter.
  const filterParam = (to.query.filter as string) || ''
  filterStore.setText(filterParam)

  // Set active state (controls UI visibility, NOT filter text)
  filterStore.setActive(!!resourceType && !to.meta.isDetail)

  // URL → Store: sync labelSelector query param to labelFilterStore.
  // afterEach timing guarantees store is populated before component mount,
  // so subscribe() in useResourceData reads correct labelSelector on first load.
  // Consistent with ns → contextStore pattern.
  // NOTE: useLabelFilterStore() here is safe — afterEach callbacks run lazily
  // (only after a navigation event), by which time app.use(createPinia()) has run.
  const labelSelectorParam = (to.query.labelSelector as string) || ''
  const labelFilterStore = useLabelFilterStore()
  labelFilterStore.setFromSelector(labelSelectorParam)

  // URL → Store: sync fieldSelector query param to fieldFilterStore.
  // Same pattern as labelFilterStore above.
  const fieldSelectorParam = (to.query.fieldSelector as string) || ''
  const fieldFilterStore = useFieldFilterStore()
  fieldFilterStore.setFromSelector(fieldSelectorParam)
})

// Note: No beforeEach guard for namespace requirement
// Cluster-scoped resources (nodes, namespaces, storageclasses, etc.) don't need namespace
// ResourceDetailPage handles a missing namespace: Secrets and ConfigMaps say it is
// missing and open nothing, other kinds open by name

// Restore route after desktop restart
// Wails app restart loses the URL, so route is saved/restored via localStorage
router.isReady().then(() => {
  const savedRoute = consumeSavedRoute()
  if (savedRoute && router.currentRoute.value.path === '/') {
    router.replace(savedRoute)
  }
})

export default router
