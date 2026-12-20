/**
 * HelmRollbackDialog.test.ts — the rollback dialog: a redeploy explains what
 * it restores and reads no other revision, missing permissions and a GitOps
 * owner are shown, and a rollback runs to its result.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { HelmOperationPlan } from '@/services/adapters/types-helm'
import HelmRollbackDialog from '../HelmRollbackDialog.vue'

const onDone = vi.fn()
const planHelmOperation = vi.fn()
const runHelmOperation = vi.fn()
const getHelmRelease = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ planHelmOperation, runHelmOperation, getHelmRelease }),
}))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))
vi.mock('@/composables/useResourceNavigation', () => ({ useResourceNavigation: () => ({ navigateToByKindKey: vi.fn() }) }))
// Monaco does not run under jsdom.
vi.mock('@/components/ReadOnlyDiff.vue', () => ({
  default: defineComponent({ props: ['original', 'modified'], template: '<pre data-testid="diff">{{ modified }}</pre>' }),
}))

function plan(overrides: Partial<HelmOperationPlan> = {}): HelmOperationPlan {
  return {
    currentRevision: 3, denied: [], permissionsUnknown: false, blockedReason: '', gitopsOwner: '', removed: [], kept: [], timeoutSeconds: 300,
    fullRenderUnavailable: '', removedObjects: [], mappedApis: [], mappingDigest: '', ...overrides,
  }
}

const target = { cluster: 'c1', namespace: 'apps', name: 'web' }

function mountDialog(revision: number) {
  return mount(HelmRollbackDialog, {
    props: { open: true, target, revision, currentRevision: 3, currentManifest: 'kind: A', onDone },
    attachTo: document.body,
  })
}

function confirmButton(): HTMLButtonElement {
  return document.querySelector('[data-testid="helm-rollback-confirm"]') as HTMLButtonElement
}

describe('HelmRollbackDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    planHelmOperation.mockReset()
    runHelmOperation.mockReset()
    getHelmRelease.mockReset()
    onDone.mockReset()
    document.body.innerHTML = ''
  })

  it('redeploys without reading another revision', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    const wrapper = mountDialog(3)
    await flushPromises()
    expect(planHelmOperation).toHaveBeenCalledWith('c1', 'apps', 'web', 'rollback', 3)
    expect(getHelmRelease).not.toHaveBeenCalled()
    expect(document.body.textContent).toContain('Only fields written in the manifest are restored')
    expect(confirmButton().disabled).toBe(false)
    // The page reloads after the operation: the next current revision must not
    // turn the redeploy into a rollback.
    await wrapper.setProps({ currentRevision: 4 })
    expect(document.body.textContent).toContain('Redeploy web (revision 3)?')
    wrapper.unmount()
  })

  it('restores an uninstalled release, and says so after the page reloads', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    const wrapper = mount(HelmRollbackDialog, {
      props: { open: true, target, revision: 3, currentRevision: 3, currentManifest: 'kind: A', restore: true },
      attachTo: document.body,
    })
    await flushPromises()
    expect(document.body.textContent).toContain('Restore web from revision 3?')
    expect(confirmButton().textContent).toContain('Restore')
    await wrapper.setProps({ restore: false, currentRevision: 4 })
    expect(document.body.textContent).toContain('Restore web from revision 3?')
    wrapper.unmount()
  })

  it('shows the target manifest, missing permissions and the GitOps owner', async () => {
    planHelmOperation.mockResolvedValueOnce(plan({
      denied: [{ verb: 'patch', group: 'apps', resource: 'deployments', namespace: 'apps' }],
      gitopsOwner: 'Flux HelmRelease flux-system/web',
    }))
    getHelmRelease.mockResolvedValueOnce({ manifest: 'kind: B' })
    const wrapper = mountDialog(1)
    await flushPromises()
    expect(getHelmRelease).toHaveBeenCalledWith('c1', 'apps', 'web', 1)
    expect(document.querySelector('[data-testid="diff"]')?.textContent).toBe('kind: B')
    expect(document.body.textContent).toContain('patch deployments.apps in apps')
    expect(document.body.textContent).toContain('Flux HelmRelease flux-system/web manages this release')
    expect(confirmButton().disabled).toBe(true)
    wrapper.unmount()
  })

  it('rolls back and reports the result', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    getHelmRelease.mockResolvedValueOnce({ manifest: 'kind: B' })
    runHelmOperation.mockImplementationOnce(async (_req, onProgress) => {
      onProgress?.('performing rollback')
      return { success: false, error: 'timed out waiting for the condition', kept: [] }
    })
    const wrapper = mountDialog(1)
    await flushPromises()
    confirmButton().click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({ kind: 'rollback', revision: 1 })
    expect(document.body.textContent).toContain('performing rollback')
    expect(document.querySelector('[data-testid="helm-op-failed"]')?.textContent).toContain('timed out')
    expect(onDone).toHaveBeenCalledTimes(1)
    expect(document.body.textContent).toContain('--timeout 300s')
    wrapper.unmount()
  })

  it('waits for the checkbox before a grave delete, and runs with the revision the plan saw', async () => {
    const crd = {
      resource: {
        apiVersion: 'apiextensions.k8s.io/v1', kind: 'CustomResourceDefinition', namespace: '', name: 'certificates.cert-manager.io',
        source: '', subchart: '', resourceType: '',
      },
      unreadable: false, crdObjects: 90, crdObjectsAtLeast: false, crdObjectsUnknown: false,
      namespacePods: 0, namespacePvcs: 0, namespaceUnknown: false, releaseNamespace: false, volumeLoss: '' as const,
    }
    planHelmOperation.mockResolvedValueOnce(plan({ removedObjects: [crd] }))
    getHelmRelease.mockResolvedValueOnce({ manifest: 'kind: B' })
    runHelmOperation.mockResolvedValueOnce({ success: true, error: '', kept: [] })
    const wrapper = mountDialog(1)
    await flushPromises()
    expect(document.querySelector('[data-testid="helm-removed-cascade"]')?.textContent).toContain('deletes its 90 objects')
    expect(confirmButton().disabled).toBe(true)
    const box = document.querySelector('[data-testid="helm-removed-confirm"] button') as HTMLButtonElement
    box.click()
    await flushPromises()
    expect(confirmButton().disabled).toBe(false)
    confirmButton().click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({ kind: 'rollback', revision: 1, expectedRevision: 3 })
    wrapper.unmount()
  })
})
