/**
 * HelmUninstallDialog.test.ts — the uninstall dialog: the plan's lists, the
 * name to type before Uninstall is enabled, a grave delete's checkbox on top,
 * nothing left to delete, a refused plan keeping it disabled, and the run
 * with the revision its plan saw and its result.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { HelmOperationPlan, HelmRemovedObject, HelmResource } from '@/services/adapters/types-helm'
import HelmUninstallDialog from '../HelmUninstallDialog.vue'

const onDone = vi.fn()
const planHelmOperation = vi.fn()
const runHelmOperation = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ planHelmOperation, runHelmOperation }),
}))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))
vi.mock('@/composables/useResourceNavigation', () => ({ useResourceNavigation: () => ({ navigateToByKindKey: vi.fn() }) }))

const deployment = { apiVersion: 'apps/v1', kind: 'Deployment', namespace: 'apps', name: 'web', source: '', subchart: '', resourceType: 'apps.deployments' }

function removedObject(resource: HelmResource, over: Partial<HelmRemovedObject> = {}): HelmRemovedObject {
  return {
    resource, unreadable: false, crdObjects: 0, crdObjectsAtLeast: false, crdObjectsUnknown: false,
    namespacePods: 0, namespacePvcs: 0, namespaceUnknown: false, releaseNamespace: false, volumeLoss: '', ...over,
  }
}

function plan(overrides: Partial<HelmOperationPlan> = {}): HelmOperationPlan {
  return {
    currentRevision: 2, denied: [], permissionsUnknown: false, blockedReason: '', gitopsOwner: '', timeoutSeconds: 300,
    fullRenderUnavailable: '', mappedApis: [], mappingDigest: '',
    removed: [deployment],
    removedObjects: [removedObject(deployment)],
    kept: [{ apiVersion: 'v1', kind: 'ConfigMap', namespace: 'apps', name: 'settings', source: '', subchart: '', resourceType: 'configmaps' }],
    ...overrides,
  }
}

const target = { cluster: 'c1', namespace: 'apps', name: 'web' }

function mountDialog() {
  return mount(HelmUninstallDialog, { props: { open: true, target, onDone }, attachTo: document.body })
}

function confirmButton(): HTMLButtonElement {
  return document.querySelector('[data-testid="helm-uninstall-confirm"]') as HTMLButtonElement
}

async function typeName(value: string) {
  const input = document.querySelector('[data-testid="helm-uninstall-name"]') as HTMLInputElement
  input.value = value
  input.dispatchEvent(new Event('input'))
  await flushPromises()
}

describe('HelmUninstallDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    planHelmOperation.mockReset()
    runHelmOperation.mockReset()
    document.body.innerHTML = ''
  })

  it('lists what goes and what stays, and wants the name typed', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    const wrapper = mountDialog()
    await flushPromises()
    expect(planHelmOperation).toHaveBeenCalledWith('c1', 'apps', 'web', 'uninstall', 0)
    const removed = document.querySelector('[data-testid="helm-removed-objects"]')?.textContent ?? ''
    expect(removed).toContain('where this release owns them (1)')
    expect(removed).toContain('web')
    expect(document.querySelector('[data-testid="helm-uninstall-kept"]')?.textContent).toContain('ConfigMap apps/settings')
    expect(confirmButton().disabled).toBe(true)
    await typeName('we')
    expect(confirmButton().disabled).toBe(true)
    await typeName('web')
    expect(confirmButton().disabled).toBe(false)
    wrapper.unmount()
  })

  it('stays disabled when the plan refuses', async () => {
    planHelmOperation.mockResolvedValueOnce(plan({ blockedReason: 'VorPilot runs from this release' }))
    const wrapper = mountDialog()
    await flushPromises()
    await typeName('web')
    expect(confirmButton().disabled).toBe(true)
    expect(document.body.textContent).toContain('VorPilot runs from this release')
    wrapper.unmount()
  })

  it('wants the checkbox for a grave delete too, and says what it takes', async () => {
    const ns = { apiVersion: 'v1', kind: 'Namespace', namespace: '', name: 'extra', source: '', subchart: '', resourceType: 'namespaces' }
    planHelmOperation.mockResolvedValueOnce(plan({ removedObjects: [removedObject(deployment), removedObject(ns, { namespacePods: 2 })] }))
    const wrapper = mountDialog()
    await flushPromises()
    expect(document.querySelector('[data-testid="helm-removed-cascade"]')?.textContent).toContain('2 pods')
    await typeName('web')
    expect(confirmButton().disabled).toBe(true)
    const box = document.querySelector('[data-testid="helm-removed-confirm"] button') as HTMLButtonElement
    box.click()
    await flushPromises()
    expect(confirmButton().disabled).toBe(false)
    wrapper.unmount()
  })

  it('says when nothing is left to delete', async () => {
    planHelmOperation.mockResolvedValueOnce(plan({ removedObjects: [] }))
    const wrapper = mountDialog()
    await flushPromises()
    expect(document.querySelector('[data-testid="helm-removed-objects"]')).toBeNull()
    expect(document.querySelector('[data-testid="helm-uninstall-nothing"]')).not.toBeNull()
    wrapper.unmount()
  })

  it('runs and shows the result with what was kept', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    runHelmOperation.mockResolvedValueOnce({ success: true, error: '', kept: ['ConfigMap/settings'] })
    const wrapper = mountDialog()
    await flushPromises()
    await typeName('web')
    confirmButton().click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({ kind: 'uninstall', keepHistory: false, name: 'web', expectedRevision: 2 })
    expect(document.querySelector('[data-testid="helm-op-success"]')).not.toBeNull()
    expect(document.body.textContent).toContain('ConfigMap/settings')
    expect(onDone).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})
