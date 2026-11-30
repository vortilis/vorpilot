/**
 * labelMappingsStore - Per-resource-type label-to-column mappings
 *
 * Allows users to promote Kubernetes labels to dedicated table columns.
 * Mappings are global (not per-cluster) and persisted in localStorage.
 *
 * Data shape: { [resourceType: string]: LabelMapping[] }
 * where LabelMapping = { labelKey: string, header: string }
 *
 * Used by getMiddleware() to inject computedColumns into the column pipeline.
 */
import { defineStore } from 'pinia'
import { ref, watch } from 'vue'

const STORAGE_KEY = 'vorp-label-mappings'

export interface LabelMapping {
  /** Kubernetes label key, e.g. 'app.kubernetes.io/version' */
  labelKey: string
  /** Column header displayed in table, e.g. 'Version' */
  header: string
}

/** Per-resource-type mappings, e.g. { pods: [...], deployments: [...] } */
export type LabelMappingsMap = Record<string, LabelMapping[]>

export const useLabelMappingsStore = defineStore('labelMappings', () => {
  // Load from localStorage
  let initial: LabelMappingsMap = {}
  try {
    const stored = localStorage.getItem(STORAGE_KEY)
    if (stored) {
      initial = JSON.parse(stored)
    }
  } catch (e) {
    console.error('[LabelMappingsStore] Failed to parse localStorage:', e)
  }

  const mappings = ref<LabelMappingsMap>(initial)

  // Persist on change (deep watch for nested mutations)
  watch(mappings, (val) => {
    try {
      localStorage.setItem(STORAGE_KEY, JSON.stringify(val))
    } catch (e) {
      console.error('[LabelMappingsStore] Failed to persist:', e)
    }
  }, { deep: true })

  /**
   * Normalize resource type: 'apps.deployments' -> 'deployments', lowercase
   */
  function normalizeType(resourceType: string): string {
    return (resourceType.split('.').pop() ?? resourceType).toLowerCase()
  }

  /** Get mappings for a resource type (normalized). */
  function getMappings(resourceType: string): LabelMapping[] {
    return mappings.value[normalizeType(resourceType)] ?? []
  }

  /** Set all mappings for a resource type (replaces existing). */
  function setMappings(resourceType: string, items: LabelMapping[]): void {
    mappings.value[normalizeType(resourceType)] = items
  }

  /** Add a single mapping for a resource type. */
  function addMapping(resourceType: string, mapping: LabelMapping): void {
    const key = normalizeType(resourceType)
    if (!mappings.value[key]) {
      mappings.value[key] = []
    }
    // Prevent duplicate labelKey for same resource type
    const existing = mappings.value[key]
    if (!existing.some(m => m.labelKey === mapping.labelKey)) {
      existing.push(mapping)
    }
  }

  /**
   * Remove a mapping by labelKey for a resource type
   */
  function removeMapping(resourceType: string, labelKey: string): void {
    const key = normalizeType(resourceType)
    const list = mappings.value[key]
    if (!list) return
    mappings.value[key] = list.filter(m => m.labelKey !== labelKey)
    // Clean up empty arrays
    if (mappings.value[key].length === 0) {
      delete mappings.value[key]
    }
  }

  /**
   * Check if a mapping exists for a resource type and label key
   */
  function hasMapping(resourceType: string, labelKey: string): boolean {
    const key = normalizeType(resourceType)
    const list = mappings.value[key]
    if (!list) return false
    return list.some(m => m.labelKey === labelKey)
  }

  /**
   * Get all resource types that have mappings configured
   */
  function getConfiguredTypes(): string[] {
    return Object.keys(mappings.value).filter(k => mappings.value[k].length > 0)
  }

  return {
    mappings,
    getMappings,
    setMappings,
    addMapping,
    removeMapping,
    hasMapping,
    getConfiguredTypes,
  }
})
