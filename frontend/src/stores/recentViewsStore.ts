/**
 * RecentViewsStore - Track last visited resource list views
 *
 * Stores up to 20 recent views for quick navigation tabs in header.
 * Only list views are tracked (not detail views, settings, or home).
 *
 * Dedup: addView deduplicates by base path (ignoring ?filter= param).
 * This allows the same view to be updated with/without a text filter
 * without creating duplicate entries.
 *
 * Tab format: "cluster/namespace/ResourceType"
 * Example: "prod/default/Pods", "dev/All/Deployments"
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'

export interface RecentView {
  path: string        // Full path including query: '/c/prod/pods?ns=default&filter=nginx'
  cluster: string     // 'prod'
  namespace: string   // 'default' or 'All'
  label: string       // 'Pods'
  icon: string        // lucide icon name: 'Box'
  timestamp: number   // For sorting by recency
}

const MAX_VIEWS = 20

/**
 * Strip the 'filter' query param from a path for dedup comparison.
 * Two paths that differ only by ?filter= are considered the same view.
 */
export function stripFilterParam(path: string): string {
  const qIdx = path.indexOf('?')
  if (qIdx === -1) return path

  const base = path.slice(0, qIdx)
  const params = new URLSearchParams(path.slice(qIdx + 1))
  params.delete('filter')

  const remaining = params.toString()
  return remaining ? `${base}?${remaining}` : base
}

export const useRecentViewsStore = defineStore('recentViews', () => {
  const views = ref<RecentView[]>([])

  /**
   * Add or update a view in the list
   * - Removes duplicate by base path (ignoring ?filter= param)
   * - Adds to beginning (most recent first)
   * - Trims to MAX_VIEWS
   */
  function addView(view: Omit<RecentView, 'timestamp'>): void {
    // Remove duplicate by base path (same view regardless of text filter)
    const basePath = stripFilterParam(view.path)
    views.value = views.value.filter(v => stripFilterParam(v.path) !== basePath)

    // Add to beginning with timestamp
    views.value.unshift({
      ...view,
      timestamp: Date.now(),
    })

    // Trim to max
    if (views.value.length > MAX_VIEWS) {
      views.value = views.value.slice(0, MAX_VIEWS)
    }
  }

  /**
   * Update the path of an existing view entry (e.g., to stamp filter into path).
   * Matches by base path (ignoring ?filter= param). No-op if not found.
   */
  function updateViewPath(oldPath: string, newPath: string): void {
    const baseOld = stripFilterParam(oldPath)
    const view = views.value.find(v => stripFilterParam(v.path) === baseOld)
    if (view && view.path !== newPath) view.path = newPath
  }

  /**
   * Remove a view by path (e.g., when closing a tab)
   */
  function removeView(path: string): void {
    const basePath = stripFilterParam(path)
    views.value = views.value.filter(v => stripFilterParam(v.path) !== basePath)
  }

  /** Remove every view of a cluster that left the catalog. */
  function removeViewsForCluster(clusterId: string): void {
    views.value = views.value.filter(v => v.cluster !== clusterId)
  }

  /**
   * Get display label for a view
   * Format: "cluster/namespace/label"
   */
  function getTabLabel(view: RecentView): string {
    return `${view.cluster}/${view.namespace}/${view.label}`
  }

  /**
   * Clear all views
   */
  function clearAll(): void {
    views.value = []
  }

  return {
    views,
    addView,
    updateViewPath,
    removeView,
    removeViewsForCluster,
    getTabLabel,
    clearAll,
  }
})
