/**
 * useKubeconfigEdit — the kubeconfig page's edits: sends one to Go with the
 * file hashes its dialog saw when it opened, reloads the model after it, and
 * keeps the last edit for the page's Undo until the next edit or until the
 * page goes. A refusal because a file changed reloads the model, so the
 * dialog sees it; every refusal comes back as Go's sentence, which quotes no
 * file. Also counts what a cluster has open in the app (useClusterImpact),
 * for the dialogs' warnings.
 */
import { ref, shallowRef, type Ref } from 'vue'
import { EditKubeconfig, UndoKubeconfigEdit } from '../../../wailsjs/go/backend/ScoutBackend'
import { backend } from '../../../wailsjs/go/models'
import { parseEditError } from './kubeconfigEdit'
import { useClusterImpact } from './useClusterImpact'

export interface LastEdit {
  id: string
  files: string[]
}

export type EditRequest = Omit<backend.KubeconfigEditRequest, 'hashes' | 'convertValues'>

export function useKubeconfigEdit(view: Ref<backend.KubeconfigView | null>, reload: () => Promise<void>) {
  const saving = ref(false)
  const lastEdit = shallowRef<LastEdit | null>(null)
  const undoError = ref('')
  const clusterImpact = useClusterImpact()

  /** Makes the edit; returns the refusal's sentence, '' when done. */
  async function run(request: EditRequest, hashes: Record<string, string>): Promise<string> {
    saving.value = true
    try {
      const result = await EditKubeconfig(backend.KubeconfigEditRequest.createFrom({ ...request, hashes }))
      lastEdit.value = { id: result.editId, files: result.files }
      undoError.value = ''
      await reload()
      return ''
    } catch (error) {
      const { code, message } = parseEditError(error)
      if (code === 'file-changed') await reload()
      return message
    } finally {
      saving.value = false
    }
  }

  async function undo(): Promise<void> {
    const edit = lastEdit.value
    if (!edit) return
    saving.value = true
    try {
      await UndoKubeconfigEdit(edit.id)
      lastEdit.value = null
      undoError.value = ''
    } catch (error) {
      undoError.value = parseEditError(error).message
      if (parseEditError(error).code === 'undo-unavailable') lastEdit.value = null
    } finally {
      saving.value = false
      await reload()
    }
  }

  function dismiss(): void {
    lastEdit.value = null
    undoError.value = ''
  }

  return { saving, lastEdit, undoError, run, undo, dismiss, clusterImpact, view }
}

export type KubeconfigEdit = ReturnType<typeof useKubeconfigEdit>
