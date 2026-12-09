/**
 * useClusterReportFacts — the node facts of the Clusters report's cards,
 * read in the background with unary list calls.
 *
 * - Only eligible clusters: HEALTHY, whose user signs in without asking (a
 *   silent exec plugin, static credentials, none). A plugin that may ask (OIDC,
 *   Teleport, Pinniped…) would start from a background read — with a dead
 *   session that is a browser tab — so those load on their page only.
 * - Only cards on screen (IntersectionObserver; without one, every card).
 * - At most REPORT_NODE_CONCURRENCY clusters at a time, each one paged list.
 * - A cluster that turns HEALTHY again reloads on that transition, at most
 *   once per RELOAD_THROTTLE_MS; one that leaves HEALTHY or the catalog drops
 *   its facts.
 * - Refresh and leaving the report start a new epoch: queued reads are
 *   dropped, answers of older reads are ignored (Wails calls cannot be
 *   aborted), the facts are cleared with the page.
 */
import { onUnmounted, shallowRef, watch } from 'vue'
import { useScoutClient } from '@/services/scoutClient'
import { useClustersStore } from '@/stores/clustersStore'
import { fetchNodeFacts, type FactState } from './lib/factFetch'
import type { NodeFacts } from './lib/nodeFacts'

const REPORT_NODE_CONCURRENCY = 2
export const RELOAD_THROTTLE_MS = 60_000

const HEALTHY = 'CLUSTER_STATUS_HEALTHY'

export function useClusterReportFacts(eligible: (context: string) => boolean) {
  const client = useScoutClient()
  const clustersStore = useClustersStore()
  const facts = shallowRef(new Map<string, FactState<NodeFacts>>())
  const visible = new Set<string>()
  const queue: string[] = []
  /** Clusters read in this epoch (one read per cluster at a time). */
  const running = new Set<string>()
  /**
   * Reads in flight, of every epoch: a Wails call goes on after Refresh drops
   * its answer, so the limit counts it until it returns.
   */
  let inFlight = 0
  const lastStart = new Map<string, number>()
  const elements = new Map<Element, string>()
  let epoch = 0
  /** The report was left: nothing more starts. */
  let left = false

  const observer = typeof IntersectionObserver === 'undefined'
    ? null
    : new IntersectionObserver(entries => {
      for (const entry of entries) {
        const context = elements.get(entry.target)
        if (!context) continue
        if (entry.isIntersecting) {
          visible.add(context)
          enqueue(context)
        } else {
          visible.delete(context)
        }
      }
    })

  function setFact(context: string, state: FactState<NodeFacts> | undefined): void {
    const next = new Map(facts.value)
    if (state) next.set(context, state)
    else next.delete(context)
    facts.value = next
  }

  function enqueue(context: string): void {
    if (!eligible(context) || facts.value.has(context) || running.has(context) || queue.includes(context)) return
    queue.push(context)
    pump()
  }

  function pump(): void {
    while (inFlight < REPORT_NODE_CONCURRENCY && queue.length > 0) {
      const context = queue.shift() as string
      // Scrolled away or no longer eligible since it was queued: comes back when seen again.
      if (!visible.has(context) || !eligible(context)) continue
      void run(context)
    }
  }

  async function run(context: string): Promise<void> {
    const my = epoch
    const current = () => my === epoch && !left && eligible(context)
    running.add(context)
    inFlight++
    lastStart.set(context, Date.now())
    setFact(context, { state: 'loading' })
    try {
      const result = await fetchNodeFacts(client, context, current)
      if (my === epoch) setFact(context, result)
    } finally {
      inFlight--
      if (my === epoch) running.delete(context)
      if (!left) pump()
    }
  }

  /** Watches a card's element; returns the cleanup for the card's unmount. */
  function observe(element: Element, context: string): () => void {
    elements.set(element, context)
    if (observer) observer.observe(element)
    else {
      visible.add(context)
      enqueue(context)
    }
    return () => {
      elements.delete(element)
      observer?.unobserve(element)
      if (![...elements.values()].includes(context)) visible.delete(context)
    }
  }

  /** Reads every eligible card on screen again. */
  function refresh(): void {
    epoch++
    queue.length = 0
    running.clear()
    facts.value = new Map()
    for (const context of visible) enqueue(context)
  }

  // Transitions of the catalog. Left HEALTHY: a read in flight is dropped,
  // what was read stays (the card shows the problem meanwhile). HEALTHY again:
  // read if nothing was, re-read only past the throttle (a flapping VPN).
  // Left the catalog: everything of it goes.
  const lastStatus = new Map<string, string>()
  watch(() => clustersStore.clusters, list => {
    const present = new Set<string>()
    for (const cluster of list) {
      present.add(cluster.context)
      const before = lastStatus.get(cluster.context)
      lastStatus.set(cluster.context, cluster.status)
      if (cluster.status !== HEALTHY) {
        if (facts.value.get(cluster.context)?.state === 'loading') setFact(cluster.context, undefined)
        continue
      }
      if (before === undefined || before === HEALTHY) continue
      if (!facts.value.has(cluster.context)) enqueue(cluster.context)
      else if (Date.now() - (lastStart.get(cluster.context) ?? 0) >= RELOAD_THROTTLE_MS) {
        setFact(cluster.context, undefined)
        enqueue(cluster.context)
      }
    }
    for (const context of [...lastStatus.keys()]) {
      if (present.has(context)) continue
      lastStatus.delete(context)
      lastStart.delete(context)
      const at = queue.indexOf(context)
      if (at >= 0) queue.splice(at, 1)
      if (facts.value.has(context)) setFact(context, undefined)
    }
  }, { immediate: true })

  // A card becomes eligible once the kubeconfig model says how its user signs in.
  watch(() => clustersStore.clusters.filter(c => eligible(c.context)).map(c => c.context).join('\n'), () => {
    for (const context of visible) enqueue(context)
  })

  onUnmounted(() => {
    left = true
    epoch++
    queue.length = 0
    running.clear()
    observer?.disconnect()
    elements.clear()
    visible.clear()
    facts.value = new Map()
  })

  return { facts, observe, refresh }
}
