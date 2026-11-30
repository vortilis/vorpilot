/**
 * useDeployValidation.ts — Deploy validation utilities.
 *
 * Provides:
 * - checkNamespaceWarnings() — validate namespaces before deploy
 * - showNamespaceWarnings() — display warning dialog
 * - showDeployDryRunErrors() — display dry-run errors with "Deploy Anyway" option
 *
 * Used by: useYamlOperations (deployManifest), useMacroToolbar (executeMacro)
 */
import {
  validateNamespaces,
  type ParsedDocument,
  type NamespaceWarning,
} from '@/features/resources/utils/yamlValidation'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useContextStore } from '@/stores/contextStore'
import type { ApplyManifestResponse, ResourceApplyResult } from '@/services/adapters/types-actions'
import type { UseDeployValidationReturn } from './types'

export function useDeployValidation(): UseDeployValidationReturn {
  const dialogStore = useActionDialogsStore()
  const discoveryStore = useDiscoveryStore()
  const contextStore = useContextStore()

  function checkNamespaceWarnings(documents: ParsedDocument[]): NamespaceWarning[] {
    return validateNamespaces(
      documents,
      contextStore.namespace,
      (rt) => discoveryStore.isNamespaced(rt)
    )
  }

  async function showNamespaceWarnings(warnings: NamespaceWarning[]): Promise<boolean> {
    const count = warnings.length
    const resourceWord = count === 1 ? 'resource has' : 'resources have'
    const result = await dialogStore.confirm({
      title: 'Missing namespace',
      message: `${count} ${resourceWord} no namespace. Select namespace in UI or add to manifest.`,
      resourceNames: warnings.map((w) => `${w.kind}/${w.name}`),
      confirmLabel: 'Deploy anyway',
      danger: false,
      warning: true,
    })
    return result === 'confirm'
  }

  async function showDeployDryRunErrors(
    result: ApplyManifestResponse,
    actionLabel?: string,
    failuresOverride?: ResourceApplyResult[],
    hint?: string,
  ): Promise<boolean> {
    // failuresOverride lets callers pre-filter out expected false positives
    // (e.g. self-provided-namespace errors) so only genuine failures are shown.
    const failedResources = failuresOverride ?? result.results?.filter((r) => r.status === 'FAILED') ?? []
    // A line of advice under the message (the dialog keeps line breaks).
    const withHint = (message: string) => (hint ? `${message}\n\n${hint}` : message)

    if (failedResources.length > 0) {
      const count = failedResources.length
      const resourceWord = count === 1 ? 'resource' : 'resources'
      const confirmResult = await dialogStore.confirm({
        title: 'Validation Failed (dry-run)',
        message: withHint(`${count} ${resourceWord} failed validation.`),
        resourceNames: failedResources.map((r) => `${r.kind}/${r.name}: ${r.errorMessage}`),
        confirmLabel: 'Close',
        danger: true,
        secondaryLabel: actionLabel ?? 'Deploy Anyway',
        secondaryDanger: true,
        wide: true,
        enterAction: 'secondary',
      })
      return confirmResult === 'secondary'
    } else {
      const confirmResult = await dialogStore.confirm({
        title: 'Validation Failed (dry-run)',
        message: withHint(result.message || 'Unknown error'),
        resourceNames: [],
        confirmLabel: 'Close',
        danger: true,
        secondaryLabel: actionLabel ?? 'Deploy Anyway',
        secondaryDanger: true,
        wide: true,
        enterAction: 'secondary',
      })
      return confirmResult === 'secondary'
    }
  }

  return {
    checkNamespaceWarnings,
    showNamespaceWarnings,
    showDeployDryRunErrors,
  }
}
