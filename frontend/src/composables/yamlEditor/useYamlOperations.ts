/**
 * useYamlOperations.ts — Thin orchestrator for YamlEditor API operations.
 *
 * Delegates to focused sub-modules:
 * - useYamlLoadSave: load, save, conflict resolution, view mode toggle
 * - useYamlDeploy: deploy manifest in createMode
 * - useYamlDelete: delete resources from manifest
 *
 * Public API (YamlOperationsReturn) and options (YamlOperationsOptions) unchanged.
 */
import type { YamlOperationsReturn, YamlOperationsOptions } from './types'
import { useYamlLoadSave } from './useYamlLoadSave'
import { useYamlDeploy } from './useYamlDeploy'
import { useYamlDelete } from './useYamlDelete'

/**
 * API operations composable.
 *
 * @param options - Configuration with props, state, validation, editor, and callbacks
 * @returns Operations methods
 */
export function useYamlOperations(options: YamlOperationsOptions): YamlOperationsReturn {
  const loadSave = useYamlLoadSave({
    props: options.props,
    state: options.state,
    validation: options.validation,
    editor: options.editor,
    onSaved: options.onSaved,
  })
  const deploy = useYamlDeploy({
    props: options.props,
    state: options.state,
    templates: options.templates,
    onDeployed: options.onDeployed,
  })
  const del = useYamlDelete({
    props: options.props,
    state: options.state,
    templates: options.templates,
  })

  return {
    loadManifest: loadSave.loadManifest,
    saveManifest: loadSave.saveManifest,
    checkForConflict: loadSave.checkForConflict,
    refreshCleanSnapshot: loadSave.refreshCleanSnapshot,
    reloadAndDiscard: loadSave.reloadAndDiscard,
    forceApply: loadSave.forceApply,
    toggleViewMode: loadSave.toggleViewMode,
    reloadForIdentity: loadSave.reloadForIdentity,
    deployManifest: deploy.deployManifest,
    deleteManifest: del.deleteManifest,
  }
}
