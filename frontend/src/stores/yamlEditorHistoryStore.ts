/**
 * yamlEditorHistoryStore.ts - History of deploy/delete operations.
 *
 * Features:
 * - Stores last 10 operations with manifest snapshots
 * - 1MB total size limit with FIFO manifest eviction
 * - localStorage persistence, per user where people are told apart
 *   (useUserScopedKey): the entries hold manifests and name clusters' objects.
 *   What is done before the user is known joins their history once they are
 * - Secret documents never stored: every snapshot, and the preview
 *   built from it, goes through redactSecretsInManifest in addEntry — the one
 *   place all writers (deploy, delete) pass. Entries stored before that are
 *   redacted once on load.
 */
import { defineStore } from 'pinia'
import { ref, computed, watch } from 'vue'
import { useUserScopedKey } from '@/composables/useUserScopedKey'
import { redactSecretsInManifest } from '@/lib/manifestRedaction'

// ═══════════════════════════════════════════════════════════════════════════
// Types
// ═══════════════════════════════════════════════════════════════════════════

export interface HistoryResourceMeta {
  kind: string
  name: string
  namespace?: string
}

export interface HistoryEntry {
  id: string
  timestamp: number
  templateId: string | null
  templateName: string | null
  action: 'deploy' | 'delete'
  result: 'success' | 'error'
  message?: string
  resourceList: HistoryResourceMeta[]
  manifest?: string
  manifestPreview: string
}

// ═══════════════════════════════════════════════════════════════════════════
// Constants
// ═══════════════════════════════════════════════════════════════════════════

const STORAGE_KEY = 'vorp:yaml-history'
/** Set once the entries stored before redaction was added have been redacted. */
const REDACTED_KEY = 'vorp:yaml-history-redacted'
const MAX_ENTRIES = 10
const MAX_TOTAL_SIZE_BYTES = 1024 * 1024 // 1 MB
const PREVIEW_LINES = 10

/** Snapshot and preview with Secret documents removed (see the header). */
function redactedSnapshot(manifest: string | undefined): Pick<HistoryEntry, 'manifest' | 'manifestPreview'> {
  const redacted = manifest === undefined ? undefined : redactSecretsInManifest(manifest)
  return {
    manifest: redacted,
    manifestPreview: (redacted ?? '').split('\n').slice(0, PREVIEW_LINES).join('\n'),
  }
}

// ═══════════════════════════════════════════════════════════════════════════
// Store
// ═══════════════════════════════════════════════════════════════════════════

export const useYamlEditorHistoryStore = defineStore('yamlEditorHistory', () => {
  const entries = ref<HistoryEntry[]>([])

  // ═══════════════════════════════════════════════════════════════════════════
  // Persistence
  // ═══════════════════════════════════════════════════════════════════════════

  /** null = not decided yet: nothing is read or written. */
  const storageKey = useUserScopedKey(STORAGE_KEY)

  function load(key: string): void {
    let stored: HistoryEntry[] = []
    try {
      stored = JSON.parse(localStorage.getItem(key) ?? '[]')
    } catch {
      // Unreadable: an empty history.
    }
    if (key === STORAGE_KEY) stored = redactStoredOnce(stored)
    // What was done while the key was not decided is this user's.
    const known = new Set(stored.map((e) => e.id))
    const early = entries.value.filter((e) => !known.has(e.id))
    entries.value = [...early, ...stored].slice(0, MAX_ENTRIES)
    if (early.length > 0) {
      evictOldestManifests()
      save()
    }
  }

  // Entries written before redaction was added may hold Secret values. A preview whose
  // manifest was evicted is dropped: ten lines may hold a Secret's data without
  // the `kind: Secret` line (kubectl output sorts data before kind). They are under
  // the shared key only: the ones per user came later.
  function redactStoredOnce(stored: HistoryEntry[]): HistoryEntry[] {
    try {
      if (localStorage.getItem(REDACTED_KEY)) return stored
      const redacted = stored.map((entry) =>
        entry.manifest === undefined
          ? { ...entry, manifestPreview: '' }
          : { ...entry, ...redactedSnapshot(entry.manifest) },
      )
      localStorage.setItem(STORAGE_KEY, JSON.stringify(redacted))
      localStorage.setItem(REDACTED_KEY, '1')
      return redacted
    } catch {
      // Storage unavailable: nothing persisted to redact.
      return stored
    }
  }

  function save(): void {
    if (storageKey.value) localStorage.setItem(storageKey.value, JSON.stringify(entries.value))
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Size Management
  // ═══════════════════════════════════════════════════════════════════════════

  function getTotalSize(): number {
    return new TextEncoder().encode(JSON.stringify(entries.value)).length
  }

  function evictOldestManifests(): void {
    // Calculate size ONCE before loop to avoid O(n²) serialization
    let currentSize = getTotalSize()
    for (let i = entries.value.length - 1; i >= 0; i--) {
      if (currentSize <= MAX_TOTAL_SIZE_BYTES) break
      if (entries.value[i].manifest) {
        // Subtract manifest size before evicting
        currentSize -= new TextEncoder().encode(entries.value[i].manifest!).length
        entries.value[i].manifest = undefined
      }
    }
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Public Methods
  // ═══════════════════════════════════════════════════════════════════════════

  function addEntry(data: Omit<HistoryEntry, 'id' | 'manifestPreview'>): void {
    const entry: HistoryEntry = {
      ...data,
      ...redactedSnapshot(data.manifest),
      id: crypto.randomUUID(),
    }

    // Add to beginning (newest first)
    entries.value.unshift(entry)

    // Trim to max entries
    if (entries.value.length > MAX_ENTRIES) {
      entries.value = entries.value.slice(0, MAX_ENTRIES)
    }

    // Evict old manifests if over size limit
    evictOldestManifests()

    save()
  }

  function clearHistory(): void {
    entries.value = []
    save()
  }

  function getEntry(id: string): HistoryEntry | undefined {
    return entries.value.find((e) => e.id === id)
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Computed
  // ═══════════════════════════════════════════════════════════════════════════

  const totalSize = computed(() => getTotalSize())
  const hasHistory = computed(() => entries.value.length > 0)

  watch(storageKey, (key, previous) => {
    if (!key) return
    if (previous && previous !== key) entries.value = []
    load(key)
  }, { immediate: true })

  return {
    entries,
    totalSize,
    hasHistory,
    addEntry,
    clearHistory,
    getEntry,
  }
})
