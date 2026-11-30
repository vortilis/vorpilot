/**
 * useYamlDelete.ts — Delete manifest operation for YamlEditor.
 *
 * Thin wrapper over useManifestDelete (the shared delete core). Owns only the
 * editor-specific concerns: cluster-id guard, the editor's `saving` flag, and
 * recording each delete round to yamlEditorHistoryStore. The parse → existence
 * check → confirm → bulk delete flow lives in useManifestDelete.
 *
 * The built-in Shell template is rendered first, as for its deploy —
 * `vorp-shell-<id>` in the selected namespace — so Delete finds what Deploy
 * created; it waits for a known identity and a namespace.
 */
import { toValue } from 'vue'
import type { Ref, ComputedRef } from 'vue'
import { useNotifications } from '@/composables/useNotifications'
import { useYamlEditorHistoryStore } from '@/stores/yamlEditorHistoryStore'
import { useYamlTemplatesStore } from '@/stores/yamlTemplatesStore'
import { useBuiltinPodSet, BUILTIN_DELETE_PARAMS } from '@/features/resources/composables/useBuiltinPodSet'
import { useManifestDelete } from './useManifestDelete'
import type { YamlEditorProps, YamlEditorStateReturn } from './types'
import type { YamlTemplate } from '@/stores/yamlTemplatesStore'

/**
 * Options for useYamlDelete composable.
 */
interface YamlDeleteOptions {
  props: () => YamlEditorProps
  state: YamlEditorStateReturn
  templates: { activeTemplateShortName: Ref<string | null>; activeTemplate: ComputedRef<YamlTemplate | null> }
}

/**
 * Delete manifest composable.
 */
export function useYamlDelete(options: YamlDeleteOptions) {
  const { props, state, templates } = options

  const { error: showError } = useNotifications()
  const historyStore = useYamlEditorHistoryStore()
  const templatesStore = useYamlTemplatesStore()
  const manifestDelete = useManifestDelete()
  const podSet = useBuiltinPodSet()

  /**
   * Delete resources defined in the editor manifest from the cluster.
   * Delegates the flow to useManifestDelete; records the result to history.
   */
  async function deleteManifest(): Promise<void> {
    const propsValue = toValue(props)
    const targetClusterId = propsValue.clusterId

    if (!targetClusterId) {
      showError('Cannot delete', 'No cluster ID specified')
      return
    }

    // Built-in: the Shell set under the name and namespace its deploy used;
    // either set with a short grace (Scout's default 30 s would leave the
    // Shell pod, whose PID 1 ignores SIGTERM, terminating that long)
    let manifest = state.editedManifest.value
    const activeName = templates.activeTemplateShortName.value
    const builtinMode = activeName ? templatesStore.getBuiltinMode(activeName) : null
    if (builtinMode === 'shell') {
      const prepared = podSet.prepare('shell', manifest)
      if (!prepared.ok) {
        podSet.warnSkipped(prepared.reason)
        return
      }
      manifest = prepared.manifest
    }

    await manifestDelete.deleteManifestResources(
      manifest,
      targetClusterId,
      state.saving,
      (summary, deleted) => {
        historyStore.addEntry({
          timestamp: Date.now(),
          templateId: templates.activeTemplateShortName.value ?? null,
          templateName: templates.activeTemplate.value?.shortName ?? null,
          action: 'delete',
          result: summary.failed === 0 ? 'success' : 'error',
          message: summary.failed > 0 ? `${summary.failed} resource(s) failed` : undefined,
          resourceList: deleted.map((ref) => ({
            kind: ref.resourceType,
            name: ref.name,
            namespace: ref.namespace || undefined,
          })),
          manifest: state.editedManifest.value,
        })
      },
      builtinMode ? { deleteParams: BUILTIN_DELETE_PARAMS } : undefined,
    )
  }

  return {
    deleteManifest,
  }
}
