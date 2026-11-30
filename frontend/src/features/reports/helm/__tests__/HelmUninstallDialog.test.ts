/**
 * HelmUninstallDialog.test.ts — the uninstall dialog: the plan's lists, the
 * name to type before Uninstall is enabled, a refused plan keeping it
 * disabled, and the run with its result.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { HelmOperationPlan } from '@/services/adapters/types-helm'
import HelmUninstallDialog from '../HelmUninstallDialog.vue'

const onDone = vi.fn()
const planHelmOperation = vi.fn()
const runHelmOperation = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ planHelmOperation, runHelmOperation }),
}))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))

function plan(overrides: Partial<HelmOperationPlan> = {}): HelmOperationPlan {
  return {
    currentRevision: 2, denied: [], permissionsUnknown: false, blockedReason: '', gitopsOwner: '', timeoutSeconds: 300,
    fullRenderUnavailable: '',
    removed: [{ apiVersion: 'apps/v1', kind: 'Deployment', namespace: 'apps', name: 'web', source: '', subchart: '', resourceType: 'apps.deployments' }],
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
    expect(document.querySelector('[data-testid="helm-uninstall-removed"]')?.textContent).toContain('Deployment apps/web')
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

  it('runs and shows the result with what was kept', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    runHelmOperation.mockResolvedValueOnce({ success: true, error: '', kept: ['ConfigMap/settings'] })
    const wrapper = mountDialog()
    await flushPromises()
    await typeName('web')
    confirmButton().click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({ kind: 'uninstall', keepHistory: false, name: 'web' })
    expect(document.querySelector('[data-testid="helm-op-success"]')).not.toBeNull()
    expect(document.body.textContent).toContain('ConfigMap/settings')
    expect(onDone).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})
