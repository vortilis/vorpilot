/**
 * HelmMapAPIsDialog.test.ts — the mapping dialog: the plan's mappings (a hook
 * marked, a dropped object said so), a refused or empty plan keeping Map
 * disabled, and the run carrying the revision and the digest the plan showed.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import type { HelmAPIMapping, HelmOperationPlan } from '@/services/adapters/types-helm'
import HelmMapAPIsDialog from '../HelmMapAPIsDialog.vue'

const onDone = vi.fn()
const planHelmOperation = vi.fn()
const runHelmOperation = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ planHelmOperation, runHelmOperation }),
}))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))

function mapping(kind: string, name: string, from: string, to: string, hook = false): HelmAPIMapping {
  return {
    resource: { apiVersion: from, kind, namespace: 'apps', name, source: '', subchart: '', resourceType: '' },
    fromApiVersion: from, toApiVersion: to, hook,
  }
}

function plan(overrides: Partial<HelmOperationPlan> = {}): HelmOperationPlan {
  return {
    currentRevision: 4, denied: [], permissionsUnknown: false, blockedReason: '', gitopsOwner: '', timeoutSeconds: 300,
    fullRenderUnavailable: '', removedObjects: [], removed: [], kept: [],
    mappedApis: [
      mapping('PodDisruptionBudget', 'web', 'policy/v1beta1', 'policy/v1'),
      mapping('CronJob', 'cleanup', 'batch/v1beta1', 'batch/v1', true),
      mapping('Widget', 'w', 'example.com/v1alpha1', ''),
    ],
    mappingDigest: 'sha256:abc',
    ...overrides,
  }
}

const target = { cluster: 'c1', namespace: 'apps', name: 'web' }

function mountDialog() {
  return mount(HelmMapAPIsDialog, { props: { open: true, target, onDone }, attachTo: document.body })
}

function confirmButton(): HTMLButtonElement {
  return document.querySelector('[data-testid="helm-map-apis-confirm"]') as HTMLButtonElement
}

describe('HelmMapAPIsDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    planHelmOperation.mockReset()
    runHelmOperation.mockReset()
    onDone.mockReset()
    document.body.innerHTML = ''
  })

  it('lists the mappings, a hook marked and a dropped object said so', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    const wrapper = mountDialog()
    await flushPromises()
    expect(planHelmOperation).toHaveBeenCalledWith('c1', 'apps', 'web', 'map-apis', 0)
    const items = document.querySelectorAll('[data-testid="helm-map-apis-list"] li')
    expect(items).toHaveLength(3)
    expect(items[0].textContent).toContain('policy/v1beta1')
    expect(items[0].textContent).toContain('policy/v1')
    expect(items[1].textContent).toContain('hook')
    expect(items[2].textContent).toContain('dropped from the records')
    expect(document.body.textContent).toContain('helm mapkubeapis web --namespace apps')
    expect(confirmButton().disabled).toBe(false)
    wrapper.unmount()
  })

  it('says what mapping a release stuck pending does', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    const wrapper = mount(HelmMapAPIsDialog, {
      props: { open: true, target, onDone, latestStatus: 'pending-upgrade' }, attachTo: document.body,
    })
    await flushPromises()
    expect(document.querySelector('[data-testid="helm-map-apis-pending"]')?.textContent).toContain('pending-upgrade')
    expect(confirmButton().disabled).toBe(false)
    wrapper.unmount()
  })

  it('stays disabled when the plan refuses or has nothing to map', async () => {
    planHelmOperation.mockResolvedValueOnce(plan({ blockedReason: 'The release is uninstalled.' }))
    let wrapper = mountDialog()
    await flushPromises()
    expect(confirmButton().disabled).toBe(true)
    expect(document.body.textContent).toContain('The release is uninstalled.')
    wrapper.unmount()

    document.body.innerHTML = ''
    planHelmOperation.mockResolvedValueOnce(plan({ mappedApis: [], mappingDigest: '' }))
    wrapper = mountDialog()
    await flushPromises()
    expect(confirmButton().disabled).toBe(true)
    wrapper.unmount()
  })

  it('runs with the revision and the mapping the plan showed', async () => {
    planHelmOperation.mockResolvedValueOnce(plan())
    runHelmOperation.mockResolvedValueOnce({ success: true, error: '', kept: [] })
    const wrapper = mountDialog()
    await flushPromises()
    confirmButton().click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({
      kind: 'map-apis', name: 'web', expectedRevision: 4, mappingDigest: 'sha256:abc',
    })
    expect(document.querySelector('[data-testid="helm-op-success"]')).not.toBeNull()
    expect(onDone).toHaveBeenCalledTimes(1)
    wrapper.unmount()
  })
})
