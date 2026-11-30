/**
 * YamlEditorSessionStore — Session-based state for Deploy view.
 *
 * Global state (not per-cluster) — user expects to find their content
 * regardless of which cluster is selected.
 *
 * In-memory only (lost on page refresh).
 */
import { defineStore } from 'pinia'
import { ref } from 'vue'
import type { ValidationResult } from '@/features/resources/utils/yamlValidation'

export interface YamlEditorSessionState {
  editedManifest: string
  originalManifest: string
  activeTemplateShortName: string | null
  activeTemplateOriginalContent: string
  showDiff: boolean
  validationResult: ValidationResult | null
  savedAt: number
}

const STALE_THRESHOLD_MS = 24 * 60 * 60 * 1000 // 24 hours

export const useYamlEditorSessionStore = defineStore('yamlEditorSession', () => {
  const state = ref<YamlEditorSessionState | null>(null)

  function save(newState: YamlEditorSessionState): void {
    state.value = newState
  }

  function get(): YamlEditorSessionState | null {
    if (!state.value) return null
    // Check staleness
    if (Date.now() - state.value.savedAt > STALE_THRESHOLD_MS) {
      state.value = null
      return null
    }
    return state.value
  }

  function clear(): void {
    state.value = null
  }

  function has(): boolean {
    return state.value !== null && Date.now() - state.value.savedAt <= STALE_THRESHOLD_MS
  }

  return { save, get, clear, has }
})
