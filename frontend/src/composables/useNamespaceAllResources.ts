/**
 * useNamespaceAllResources — fan-out listResources per namespaced Kind.
 *
 * Discovers all namespaced + listable Kinds from discoveryStore, excludes Kinds
 * with dedicated sections in the namespace detail (Pods/ResourceQuota/LimitRange),
 * and runs a bounded Promise.allSettled fan-out via runWithConcurrency.
 *
 * Lifecycle:
 *  - Waits for discoveryStore.isReady before initial fetch (watchEffect gate)
 *  - Reactive to clusterId / namespace — accepts MaybeRefOrGetter<string> so a
 *    same-route param change (the router-view in AppLayout.vue has no :key)
 *    re-fans-out automatically
 *  - 403 errors → hide kind silently (RBAC, normal in multi-tenant)
 *  - Other errors → keep block, expose error state, allow per-block retry
 *  - On unmount: clears all internal state, drops in-flight stale fetches
 *    via mounted flag + monotonic generation counter
 *
 * Returns:
 *  - groups: ComputedRef<KindGroup[]> sorted by kind, then group
 *  - loading: true while ANY non-hidden kind is fetching
 *  - ready: mirrors discoveryStore.isReady (used by view for the gate UX)
 *  - refresh(): re-fan-out all kinds (reconciles existing blocks; preserves
 *    items + flips loading=true per block — no skeleton flicker on refresh)
 *  - refreshKind(kindKey): re-fetch one kind (no generation bump)
 *
 * Per-Kind errors are exposed inside each KindGroup.error string (rendered
 * by KindGroupBlock). There is no top-level `error` ref — the only top-level
 * failure mode would be "discovery never became ready", and that is already
 * surfaced via `ready === false` + the view's "Waiting for discovery…" state.
 */
import {
  ref,
  computed,
  watch,
  onScopeDispose,
  toValue,
  type ComputedRef,
  type MaybeRefOrGetter,
} from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'
import { useScoutClient } from '@/services/scoutClient'
import { useDiscoveryStore, buildResourceKey } from '@/stores/discoveryStore'
import { runWithConcurrency } from '@/lib/runWithConcurrency'

/** Resource keys (group.name) excluded — already covered by dedicated NS sections. */
const EXCLUDED_RESOURCE_KEYS: ReadonlySet<string> = new Set([
  'pods',
  'resourcequotas',
  'limitranges',
])

/**
 * Concurrency cap for per-Kind fan-out.
 *
 * Rationale:
 *  - A typical cluster exposes 50-80 namespaced+listable Kinds; capping at 8
 *    keeps total fan-out time around ~10 × per-call latency (~3-5 s for a
 *    50 ms-latency cluster, which is well inside the manual smoke target of 5 s).
 *  - In gRPC-Web mode the browser caps HTTP/1.1 connections per origin at 6;
 *    over HTTP/2 the soft limit is ~100. 8 sits just above the HTTP/1.1 cap so
 *    on HTTP/1.1 we never queue more than ~2 extra calls at the socket layer
 *    (browsers handle that gracefully); on HTTP/2 we get full multiplexing.
 *  - In Wails (native gRPC over HTTP/2) we are not bound by browser limits —
 *    8 is comfortable for the embedded Scout client without thrashing the
 *    underlying watch caches.
 *  - Sibling precedent: `useHealthStats` uses MAX_CONCURRENT_STATS = 6 for
 *    per-node stats polling — same family of bounded fan-out.
 */
const CONCURRENCY_LIMIT = 8

export interface KindGroupItem {
  name: string
  creationTimestamp: string | undefined  // ISO string from metadata.creationTimestamp
}

export interface KindGroup {
  kindKey: string             // buildResourceKey(group, name) — stable identifier
  kind: string                // singular display name (e.g. 'Service')
  group: string               // API group (empty for core)
  items: KindGroupItem[]
  loading: boolean
  error: string | null
}

interface KindBlockState extends KindGroup {
  hidden: boolean             // true if 403 detected — never rendered
}

/**
 * Options accept reactive sources (`Ref<string>`, `ComputedRef<string>`, getter,
 * or plain string). Reactivity matters because `<router-view>` reuses the
 * NamespaceAllResourcesView instance across `/c/:cluster/:resourceType/:name/all-resources`
 * navigations (no `:key` on the router-view in `AppLayout.vue`), so route
 * params change in-place without remount. Reading via `toValue()` inside
 * `watchEffect` lets the composable re-fan-out when `cluster` or `namespace` changes.
 */
export interface UseNamespaceAllResourcesOptions {
  clusterId: MaybeRefOrGetter<string>
  namespace: MaybeRefOrGetter<string>
}

export interface UseNamespaceAllResourcesReturn {
  groups: ComputedRef<KindGroup[]>
  loading: ComputedRef<boolean>
  ready: ComputedRef<boolean>
  refresh: () => Promise<void>
  refreshKind: (kindKey: string) => Promise<void>
}

/** True if `err` indicates a 403 (gRPC PermissionDenied or string-matched Wails error). */
function is403(err: unknown): boolean {
  if (err instanceof ConnectError && err.code === Code.PermissionDenied) return true
  const msg = String((err as { message?: string })?.message ?? err).toLowerCase()
  return /forbidden|403/.test(msg)
}

export function useNamespaceAllResources(
  opts: UseNamespaceAllResourcesOptions,
): UseNamespaceAllResourcesReturn {
  const client = useScoutClient()
  const discovery = useDiscoveryStore()

  // Per-Kind state. Map keyed by buildResourceKey(group, name).
  const blocks = ref<Map<string, KindBlockState>>(new Map())

  // Lifecycle guards (mirror useRelatedResources.ts + ManifestExportDialog generation)
  let mounted = true
  let generation = 0

  function listableNamespacedKinds(): { group: string; kind: string; name: string }[] {
    return discovery.resourceList
      .filter(r => r.namespaced
        && r.verbs.includes('list')
        // Defensive subresource filter: mirrors useNavigation.ts. Subresources
        // almost never expose 'list' verb in discovery (so the previous line
        // already excludes them in practice), but the extra guard protects
        // against discovery quirks and keeps the intent explicit.
        && !r.name.includes('/')
        && !EXCLUDED_RESOURCE_KEYS.has(buildResourceKey(r.group, r.name)))
      .slice()
      .sort((a, b) => a.kind.localeCompare(b.kind) || a.group.localeCompare(b.group))
  }

  function emptyBlock(r: { group: string; kind: string; name: string }): KindBlockState {
    return {
      kindKey: buildResourceKey(r.group, r.name),
      kind: r.kind,
      group: r.group,
      items: [],
      loading: true,
      error: null,
      hidden: false,
    }
  }

  async function fetchKind(kindKey: string, gen: number): Promise<void> {
    if (!client.listResources) {
      const block = blocks.value.get(kindKey)
      if (block && mounted && gen === generation) {
        block.loading = false
        block.error = 'listResources not available on current adapter'
        blocks.value = new Map(blocks.value)
      }
      return
    }
    try {
      const response = await client.listResources({
        clusterId: toValue(opts.clusterId),
        namespace: toValue(opts.namespace),
        resourceType: kindKey,
      })
      if (!mounted || gen !== generation) return
      const block = blocks.value.get(kindKey)
      if (!block) return
      block.items = response.items.map(item => {
        const md = (item.metadata ?? {}) as Record<string, unknown>
        return {
          name: String(md.name ?? ''),
          creationTimestamp: typeof md.creationTimestamp === 'string'
            ? md.creationTimestamp
            : undefined,
        }
      })
      block.loading = false
      block.error = null
      block.hidden = false  // a successful fetch overrides any prior 403
      blocks.value = new Map(blocks.value)  // trigger reactivity
    } catch (err) {
      if (!mounted || gen !== generation) return
      const block = blocks.value.get(kindKey)
      if (!block) return
      if (is403(err)) {
        block.hidden = true
        block.items = []
        block.error = null
      } else {
        block.error = err instanceof Error ? err.message : 'Failed to fetch'
      }
      block.loading = false
      blocks.value = new Map(blocks.value)
    }
  }

  /**
   * Reconcile blocks against the current discovery snapshot.
   *
   *  - Adds blocks for newly-discovered Kinds (initial loading state).
   *  - Drops blocks for Kinds no longer present in discovery.
   *  - Preserves existing block content (items, error, hidden) for Kinds that
   *    remain — only flips `loading = true` so the UI shows refresh feedback
   *    per-block without flashing the populated tables blank.
   *
   * Returns the (sorted) kind list to fan out against.
   */
  function reconcileBlocks(): readonly { group: string; kind: string; name: string }[] {
    const kinds = listableNamespacedKinds()
    const next = new Map<string, KindBlockState>()
    for (const r of kinds) {
      const key = buildResourceKey(r.group, r.name)
      const prev = blocks.value.get(key)
      if (prev) {
        next.set(key, { ...prev, loading: true, error: null })
      } else {
        next.set(key, emptyBlock(r))
      }
    }
    blocks.value = next
    return kinds
  }

  async function refresh(): Promise<void> {
    if (!discovery.isReady) return
    const gen = ++generation
    const kinds = reconcileBlocks()
    await runWithConcurrency(
      kinds,
      r => fetchKind(buildResourceKey(r.group, r.name), gen),
      CONCURRENCY_LIMIT,
    )
  }

  async function refreshKind(kindKey: string): Promise<void> {
    if (!discovery.isReady) return  // defensive — block-level Retry buttons are
                                    // not gated by the view's `:disabled="!ready"`
    const block = blocks.value.get(kindKey)
    if (!block) return
    block.loading = true
    block.error = null
    blocks.value = new Map(blocks.value)
    // NOTE: do NOT increment generation — refreshKind is per-block and is
    // expected to coexist with concurrent global refresh.
    //
    // Race semantics with a concurrent `refresh()`:
    //  - If `refresh()` fires AFTER this read of `generation`, it will advance
    //    the counter and this fetch bails at the gen guard. ✅
    //  - If `refresh()` fired BEFORE this read but its per-kind fetch for
    //    `kindKey` hasn't resolved yet, BOTH fetches share the same `gen` and
    //    BOTH can pass the guard. The last-resolved one wins. This is benign:
    //    both calls request the same data; the only observable effect is one
    //    redundant network round-trip.
    await fetchKind(kindKey, generation)
  }

  // Auto-fan-out trigger.
  //  - Runs initially when `discovery.isReady` flips to `true`.
  //  - Re-runs when the consumer's `clusterId` or `namespace` changes
  //    (router-view reuses this view across params — see Options docstring).
  //  - On a (cluster, namespace) change, the prior items are NOT semantically
  //    valid for the new context (kinds are cluster-scoped, but the items in a
  //    Kind belong to the OLD namespace), so the Map is cleared first to avoid
  //    flashing cross-namespace data via reconcile preservation.
  //  - Each run goes through `refresh()`, which increments `generation` and
  //    cancels stale fetches via the gen guard.
  //
  // NOT tracked: `discovery.resourceList`.
  //  The store rebuilds its internal `resources` Map on every snapshot event
  //  (~15-20s keepalive / reconnect), which would otherwise trigger a
  //  refresh() per heartbeat and produce periodic auto-updates the user did
  //  not request. If a CRD appears mid-session, the user can click the header
  //  Refresh button to rediscover and re-fan-out.
  //
  // Why `watch` with explicit sources instead of `watchEffect`:
  //  Auto-tracking via `watchEffect` would inadvertently subscribe to `blocks`
  //  (since `reconcileBlocks()` reads `blocks.value.get(key)` synchronously
  //  before the first await), and then every `blocks.value = new Map(...)`
  //  write inside `fetchKind` would re-trigger the watchEffect → infinite
  //  fan-out loop. Explicit sources keep tracking scoped to just what matters.
  let prevContextKey: string | null = null  // `${clusterId}\x00${namespace}`
  watch(
    () => ({
      ready: discovery.isReady,
      cluster: toValue(opts.clusterId),
      namespace: toValue(opts.namespace),
    }),
    (curr) => {
      if (!mounted) return
      if (!curr.ready) return
      const ctx = `${curr.cluster}\x00${curr.namespace}`
      if (prevContextKey !== null && prevContextKey !== ctx) {
        // (cluster, namespace) changed since last run — drop prior items so the
        // reconcile preservation in refresh() does not leak OLD namespace's
        // content into the NEW namespace's view (kinds match across namespaces
        // but their items do not).
        blocks.value = new Map()
      }
      prevContextKey = ctx
      void refresh()
    },
    { immediate: true },
  )

  // onScopeDispose fires both on component unmount (Vue wraps each component
  // in an effect scope) AND on explicit `effectScope().stop()` — the latter is
  // used by unit tests to assert post-unmount cleanup without a Vue component.
  onScopeDispose(() => {
    mounted = false
    generation++
    blocks.value = new Map()  // free references to fetched items
  })

  const groups = computed<KindGroup[]>(() =>
    Array.from(blocks.value.values())
      .filter(b => !b.hidden && (b.loading || b.error !== null || b.items.length > 0))
      .map(({ hidden: _h, ...rest }) => rest),
  )
  const loading = computed(() =>
    Array.from(blocks.value.values()).some(b => !b.hidden && b.loading),
  )
  const ready = computed(() => discovery.isReady)

  return { groups, loading, ready, refresh, refreshKind }
}
