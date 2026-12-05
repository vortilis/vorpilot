/**
 * KubeconfigActions.test.ts — the kubeconfig card's edit actions: which are
 * offered (a context in effect, an overridden one, a cluster, a user, a file
 * that cannot be edited), the rename form (sends the hashes the dialog saw,
 * shows Go's refusal, closes when done, warns of what the cluster has open,
 * refuses to save once a file changed), the namespace picked from the
 * cluster's own while it is connected (found by search) and typed when not,
 * "No user" picked from the list and sent as empty, delete (what Go's
 * preview names, the unused cluster and user by default, Delete off while the
 * preview is redone, the current context taken over by an overridden
 * definition) and use as current.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick, reactive, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import KubeconfigActions from '../KubeconfigActions.vue'
import type { ClusterImpact } from '../kubeconfigEdit'
import type { KubeconfigEdit } from '../useKubeconfigEdit'
import type { backend } from '../../../../wailsjs/go/models'
import { FIRST, SECOND, kubeconfigFixture } from './kubeconfigFixture'

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))

const PreviewKubeconfigDelete = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  PreviewKubeconfigDelete: (req: unknown) => PreviewKubeconfigDelete(req),
}))

const listResources = vi.fn()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ listResources: (r: unknown) => listResources(r) }) }))

const catalog = reactive({ clusters: [] as { context: string; status: string }[] })
vi.mock('@/stores/clustersStore', () => ({ useClustersStore: () => catalog }))

const run = vi.fn()
let impact: ClusterImpact

function fakeEdit(): KubeconfigEdit {
  return {
    saving: ref(false),
    run: (request: unknown, hashes: unknown) => run(request, hashes),
    clusterImpact: () => impact,
  } as unknown as KubeconfigEdit
}

function mountActions(id: string, view: backend.KubeconfigView = kubeconfigFixture()): VueWrapper {
  return mount(KubeconfigActions, { props: { view, id, edit: fakeEdit() }, attachTo: document.body })
}

function body(testId: string): HTMLElement | null {
  return document.querySelector(`[data-testid="${testId}"]`)
}

/** The items of an open SearchSelect list. */
function options(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>('[role="option"]'))
}

function buttonsOf(wrapper: VueWrapper): string[] {
  return wrapper.findAll('[data-testid^="kubeconfig-action-"]').map(b => b.text())
}

/** A button of the open confirmation, by its label (the key hint follows it). */
function confirmButton(label: string): HTMLButtonElement {
  const dialog = document.querySelector('[role="dialog"]')!
  return Array.from(dialog.querySelectorAll('button')).find(b => b.textContent?.trim().startsWith(label))!
}

describe('KubeconfigActions', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    document.body.innerHTML = ''
    run.mockReset().mockResolvedValue('')
    impact = { pinnedViews: 0, open: false, panelTabs: 0, portForwards: 0 }
    PreviewKubeconfigDelete.mockReset().mockResolvedValue({ deleted: [], kept: [], revealed: [] })
    listResources.mockReset().mockResolvedValue({ items: [{ metadata: { name: 'payments' } }, { metadata: { name: 'billing' } }] })
    catalog.clusters = [{ context: 'prod', status: 'CLUSTER_STATUS_HEALTHY' }]
  })

  it('offers every edit of a context in effect', () => {
    expect(buttonsOf(mountActions('context:1:prod'))).toEqual(['Rename', 'Namespace', 'Cluster', 'User', 'Use as current', 'Delete'])
    expect(buttonsOf(mountActions('context:2:stage'))).not.toContain('Use as current') // already current
  })

  it('offers Delete for every entry, New context for a cluster in effect', () => {
    expect(buttonsOf(mountActions('context:2:twice'))).toEqual(['Delete'])
    expect(buttonsOf(mountActions('cluster:1:stage-old'))).toEqual(['New context', 'Delete'])
    expect(buttonsOf(mountActions('cluster:1:prod'))).toEqual(['New context', 'Delete'])
    expect(buttonsOf(mountActions('user:1:oidc'))).toEqual(['Delete'])
  })

  it("picks the namespace from the cluster's own, read once while it is connected", async () => {
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-namespace"]').trigger('click')
    await flushPromises()
    expect(listResources).toHaveBeenCalledWith({ clusterId: 'prod', namespace: '', resourceType: 'namespaces' })
    expect(body('kubeconfig-form-namespace-pick')!.textContent).toContain('payments')
    expect(body('kubeconfig-form-namespace')).toBeNull()
  })

  it('finds a namespace by search and saves it', async () => {
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-namespace"]').trigger('click')
    await flushPromises()
    body('kubeconfig-form-namespace-pick')!.click()
    await flushPromises()
    const search = document.querySelector<HTMLInputElement>('input[placeholder="Search namespaces…"]')!
    search.value = 'bill'
    search.dispatchEvent(new Event('input'))
    await flushPromises()
    const shown = options().filter(o => o.style.display !== 'none').map(o => o.textContent!.trim())
    expect(shown).toEqual(['billing'])
    options().find(o => o.textContent!.trim() === 'billing')!.click()
    await flushPromises()
    body('kubeconfig-form-save')!.click()
    await flushPromises()
    expect(run).toHaveBeenCalledWith(expect.objectContaining({ op: 'set-namespace', value: 'billing' }), expect.anything())
  })

  it('picks no user from the list, sent as empty', async () => {
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-user"]').trigger('click')
    body('kubeconfig-form-pick')!.click()
    await flushPromises()
    options().find(o => o.textContent!.trim() === 'No user')!.click()
    await flushPromises()
    expect(body('kubeconfig-form-pick')!.textContent).toContain('No user')
    body('kubeconfig-form-save')!.click()
    await flushPromises()
    expect(run).toHaveBeenCalledWith(expect.objectContaining({ op: 'set-user', value: '' }), expect.anything())
  })

  it('asks for a namespace by name when the cluster is not connected', async () => {
    catalog.clusters = [{ context: 'prod', status: 'CLUSTER_STATUS_UNHEALTHY' }]
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-namespace"]').trigger('click')
    await flushPromises()
    expect(listResources).not.toHaveBeenCalled()
    expect(body('kubeconfig-form-namespace')).not.toBeNull()
    expect(body('kubeconfig-form-namespace-hint')).not.toBeNull()
  })

  it('says why a file cannot be edited', () => {
    const view = kubeconfigFixture()
    view.files[0] = { ...view.files[0], writable: false } as backend.KubeconfigViewFile
    const wrapper = mountActions('context:1:prod', view)
    expect(wrapper.find('[data-testid="kubeconfig-actions-blocked"]').text()).toContain('cannot be written')
    expect(buttonsOf(wrapper)).toEqual([])
  })

  it('renames with the hashes the dialog saw, and closes when done', async () => {
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-rename"]').trigger('click')
    const input = body('kubeconfig-form-name') as HTMLInputElement
    input.value = 'prod-2'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    body('kubeconfig-form-save')!.click()
    await flushPromises()
    expect(run).toHaveBeenCalledWith(
      expect.objectContaining({ op: 'rename-context', file: FIRST, name: 'prod', newName: 'prod-2' }),
      { [FIRST]: 'h1', [SECOND]: 'h2' },
    )
    expect(body('kubeconfig-form-dialog')).toBeNull()
  })

  it("shows Go's refusal and keeps the form open", async () => {
    run.mockResolvedValue('context "stage" is already defined.')
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-rename"]').trigger('click')
    const input = body('kubeconfig-form-name') as HTMLInputElement
    input.value = 'stage'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    body('kubeconfig-form-save')!.click()
    await flushPromises()
    expect(body('kubeconfig-form-error')!.textContent).toContain('already defined')
  })

  it('warns of what the cluster has open', async () => {
    impact = { pinnedViews: 1, open: true, panelTabs: 2, portForwards: 0 }
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-namespace"]').trigger('click')
    const warnings = body('kubeconfig-form-warnings')!.textContent!
    expect(warnings).toContain('prod is open: its views reload.')
    expect(warnings).toContain('Scout closes 2 terminal or log tabs of prod.')
  })

  it('does not save once a file changed since the dialog opened', async () => {
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-rename"]').trigger('click')
    const changed = kubeconfigFixture()
    changed.files[0] = { ...changed.files[0], hash: 'changed' } as backend.KubeconfigViewFile
    await wrapper.setProps({ view: changed })
    expect(body('kubeconfig-form-stale')).not.toBeNull()
    expect((body('kubeconfig-form-save') as HTMLButtonElement).disabled).toBe(true)
  })

  it("deletes what Go's preview names, with the unused cluster and user by default", async () => {
    PreviewKubeconfigDelete.mockResolvedValue({
      deleted: [{ kind: 'context', name: 'prod', file: FIRST }],
      kept: [{ kind: 'user', name: 'oidc', file: FIRST, reason: 'used by context "twice"' }],
      revealed: [],
    })
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-delete"]').trigger('click')
    await flushPromises()
    expect(PreviewKubeconfigDelete.mock.calls[0][0]).toMatchObject({ entries: [{ kind: 'context', name: 'prod', file: FIRST }], deleteUnused: true })
    expect(body('kubeconfig-delete-kept')!.textContent).toContain('used by context "twice"')
    body('kubeconfig-delete-confirm')!.click()
    await flushPromises()
    expect(run).toHaveBeenCalledWith(
      expect.objectContaining({ op: 'delete-entries', entries: [{ kind: 'context', name: 'prod', file: FIRST }], deleteUnused: true }),
      expect.anything(),
    )
  })

  it('redoes the preview without the unused cluster and user, Delete off until it comes', async () => {
    PreviewKubeconfigDelete.mockResolvedValue({ deleted: [{ kind: 'user', name: 'oidc', file: FIRST }], kept: [], revealed: [] })
    const wrapper = mountActions('user:1:oidc')
    await wrapper.find('[data-testid="kubeconfig-action-delete"]').trigger('click')
    await flushPromises()
    const confirm = body('kubeconfig-delete-confirm') as HTMLButtonElement
    expect(confirm.disabled).toBe(false)
    body('kubeconfig-delete-unused')!.click()
    await nextTick()
    expect(confirm.disabled).toBe(true)
    await flushPromises()
    expect(PreviewKubeconfigDelete.mock.calls.at(-1)![0]).toMatchObject({ deleteUnused: false })
    expect(confirm.disabled).toBe(false)
  })

  it('warns that the current context means the overridden definition once its own is deleted', async () => {
    PreviewKubeconfigDelete.mockResolvedValue({
      deleted: [{ kind: 'context', name: 'stage', file: SECOND }],
      kept: [],
      revealed: [{ kind: 'context', name: 'stage', file: FIRST }],
    })
    const wrapper = mountActions('context:2:stage')
    await wrapper.find('[data-testid="kubeconfig-action-delete"]').trigger('click')
    await flushPromises()
    expect(body('kubeconfig-delete-warnings')!.textContent).toContain("stage is kubectl's current context; its definition in config takes effect.")
  })

  it('uses a context as current, naming the file kubectl writes', async () => {
    const wrapper = mountActions('context:1:prod')
    await wrapper.find('[data-testid="kubeconfig-action-use"]').trigger('click')
    expect(document.querySelector('[role="dialog"]')!.textContent).toContain('written to config, the first file of the list')
    confirmButton('Use').click()
    await flushPromises()
    expect(run).toHaveBeenCalledWith(expect.objectContaining({ op: 'use-context', name: 'prod', file: FIRST }), expect.anything())
  })
})
