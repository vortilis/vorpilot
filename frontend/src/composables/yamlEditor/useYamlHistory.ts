/**
 * useYamlHistory.ts - UI logic for loading history entries.
 *
 * Handles:
 * - Loading entries with discard confirmation
 * - Template restoration
 * - Fallback content generation for evicted manifests
 * - Time formatting
 */
import { computed } from 'vue'
import {
  useYamlEditorHistoryStore,
  type HistoryEntry,
} from '@/stores/yamlEditorHistoryStore'
import { useYamlTemplatesStore } from '@/stores/yamlTemplatesStore'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import type { YamlHistoryOptions, YamlHistoryReturn } from './types'

export function useYamlHistory(options: YamlHistoryOptions): YamlHistoryReturn {
  const historyStore = useYamlEditorHistoryStore()
  const templatesStore = useYamlTemplatesStore()
  const dialogStore = useActionDialogsStore()

  // ═══════════════════════════════════════════════════════════════════════════
  // Helpers
  // ═══════════════════════════════════════════════════════════════════════════

  function formatEntryTime(timestamp: number): string {
    const today = new Date().setHours(0, 0, 0, 0)
    const entryDate = new Date(timestamp)
    const timeStr = entryDate.toLocaleTimeString('en-US', {
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    })

    if (timestamp >= today) {
      return timeStr
    }

    const dateStr = entryDate.toLocaleDateString('en-US', {
      month: 'short',
      day: 'numeric',
    })
    return `${dateStr}, ${timeStr}`
  }

  function generateFallbackContent(entry: HistoryEntry): string {
    const lines: string[] = [
      `# History entry from ${new Date(entry.timestamp).toLocaleString('en-US', { dateStyle: 'long', timeStyle: 'short' })}`,
      `# Action: ${entry.action} (${entry.result})`,
    ]

    if (entry.templateName) {
      lines.push(`# Template: ${entry.templateName}`)
    }
    if (entry.message) {
      lines.push(`# Error: ${entry.message}`)
    }

    lines.push(`#`)
    lines.push(`# Original manifest was evicted to save storage space.`)
    lines.push(`# Resources that were ${entry.action === 'deploy' ? 'deployed' : 'deleted'}:`)
    lines.push(`#`)

    for (const res of entry.resourceList) {
      const ns = res.namespace ? ` (namespace: ${res.namespace})` : ''
      lines.push(`#   - ${res.kind}/${res.name}${ns}`)
    }

    lines.push(`#`)
    lines.push(`# Re-create your manifest based on this information.`)

    return lines.join('\n')
  }

  // ═══════════════════════════════════════════════════════════════════════════
  // Load Entry
  // ═══════════════════════════════════════════════════════════════════════════

  async function handleLoadHistoryEntry(entryId: string): Promise<void> {
    const entry = historyStore.getEntry(entryId)
    if (!entry) return

    // Confirm discard if unsaved changes
    if (options.hasUnsavedChanges.value) {
      const result = await dialogStore.confirm({
        title: 'Discard unsaved changes?',
        message: 'Loading this history entry will replace your current content.',
        resourceNames: ['Current manifest'],
        confirmLabel: 'Discard & Load',
        danger: true,
      })
      if (result !== 'confirm') return
    }

    // Get content (manifest or fallback)
    const content = entry.manifest ?? generateFallbackContent(entry)

    // Restore template state
    if (entry.templateId) {
      const template = templatesStore.getByShortName(entry.templateId)
      if (template) {
        options.setActiveTemplate(entry.templateId, template.content)
      } else {
        options.setActiveTemplate(null, '')
      }
    } else {
      options.setActiveTemplate(null, '')
    }

    // Set content
    options.setContent(content, content)
    options.setEditorValue(content)
    options.validate()
  }

  return {
    entries: computed(() => historyStore.entries),
    hasHistory: computed(() => historyStore.hasHistory),
    formatEntryTime,
    handleLoadHistoryEntry,
    clearHistory: () => historyStore.clearHistory(),
  }
}
