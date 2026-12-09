// AffinityDialog.test.ts — the Affinity dialog fills its form from the
// workload, counts the nodes the pods fit, applies one merge patch (dry run
// first) and resolves its store entry; a failed patch stays in the dialog.
import { mount, flushPromises } from '@vue/test-utils'
import { ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import AffinityDialog from '../AffinityDialog.vue'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'

const keyboard = vi.hoisted(() => ({ options: undefined as Record<string, unknown> | undefined }))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: (options: Record<string, unknown>) => {
    keyboard.options = options
    return { dialogRef: ref(null) }
  },
}))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => true }))

const client = {
  getManifest: vi.fn(),
  listResources: vi.fn(),
  patchResource: vi.fn(),
}
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => client }))

const passthrough = { template: '<div><slot /></div>' }
const stubs = {
  Dialog: passthrough, DialogContent: passthrough, DialogDescription: passthrough, DialogFooter: passthrough, DialogHeader: passthrough,
  DialogTitle: passthrough, KeyboardHint: passthrough,
  Tabs: passthrough, TabsList: passthrough, TabsTrigger: passthrough, TabsContent: passthrough,
  Button: { emits: ['click'], template: '<button @click="$emit(\'click\')"><slot /></button>' },
  Input: {
    props: ['modelValue'], emits: ['update:modelValue'],
    template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  },
}

const deployment = {
  metadata: { name: 'api' },
  spec: { template: { metadata: { labels: { app: 'api' } }, spec: { nodeSelector: { disktype: 'ssd' } } } },
}
const node = (name: string, labels: Record<string, string>, extra: Record<string, unknown> = {}) =>
  ({ metadata: { name, labels }, spec: extra })

const ref_ = (name: string, resourceType = 'apps.deployments') => ({ uid: '', clusterId: 'c1', namespace: 'web', name, resourceType })

async function open(resourceType = 'apps.deployments') {
  const store = useActionDialogsStore()
  const wrapper = mount(AffinityDialog, { global: { stubs } })
  const result = store.showCustomDialog<{ applied: boolean }>('action.affinity', { resource: ref_('api', resourceType) })
  await flushPromises()
  return { wrapper, result, store }
}

/** A promise with its resolve and reject at hand. */
function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

const applyButton = (wrapper: ReturnType<typeof mount>) => wrapper.get('[data-testid="affinity-apply"]')

describe('AffinityDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    client.getManifest.mockResolvedValue({ manifest: JSON.stringify(deployment) })
    client.listResources.mockResolvedValue({
      items: [
        node('n1', { disktype: 'ssd' }),
        node('n2', { disktype: 'ssd' }, { taints: [{ key: 'gpu', value: 'true', effect: 'NoSchedule' }] }),
        node('n3', { disktype: 'hdd' }),
      ],
      continueToken: '',
    })
    client.patchResource.mockResolvedValue({})
  })

  test('fills the form from the pod spec and counts the nodes that fit', async () => {
    const { wrapper } = await open()

    expect(client.getManifest).toHaveBeenCalledWith(expect.objectContaining({ resourceType: 'apps.deployments', name: 'api', format: 'json' }))
    const row = wrapper.get('[data-testid="affinity-selector-row"]')
    expect((row.findAll('input')[0].element as HTMLInputElement).value).toBe('disktype')
    expect(wrapper.get('[data-testid="affinity-fit"]').text()).toContain('Pods can run on 1 of 3 nodes')
    expect(applyButton(wrapper).attributes('disabled')).toBeDefined()
    expect(wrapper.find('[data-testid="kubectl-equivalent"]').exists()).toBe(false)
  })

  test('applies the merge patch, dry run first, and resolves', async () => {
    const { wrapper, result } = await open()
    await wrapper.get('[aria-label="Remove the label"]').trigger('click')

    expect(wrapper.get('[data-testid="affinity-fit"]').text()).toContain('Pods can run on 2 of 3 nodes')
    expect(wrapper.text()).toContain('Changing the pod template starts a rollout.')
    expect(wrapper.get('[data-testid="kubectl-equivalent-text"]').text())
      .toContain("kubectl --context=c1 patch deployments.apps/api --type merge -p")

    await applyButton(wrapper).trigger('click')
    await flushPromises()

    const patch = { spec: { template: { spec: { nodeSelector: null, affinity: null, tolerations: null } } } }
    expect(client.patchResource).toHaveBeenCalledTimes(2)
    expect(client.patchResource.mock.calls[0][0]).toMatchObject({ patchType: 'MERGE', dryRun: true, namespace: 'web' })
    expect(JSON.parse(client.patchResource.mock.calls[0][0].patch)).toEqual(patch)
    expect(client.patchResource.mock.calls[1][0].dryRun).toBeUndefined()
    expect(await result).toEqual({ applied: true })
  })

  test('a refused dry run is shown and nothing is written', async () => {
    client.patchResource.mockRejectedValueOnce(new Error('admission webhook denied'))
    const { wrapper, store } = await open()
    await wrapper.get('[aria-label="Remove the label"]').trigger('click')
    await applyButton(wrapper).trigger('click')
    await flushPromises()

    expect(client.patchResource).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[data-testid="affinity-error"]').text()).toContain('admission webhook denied')
    expect(store.getCustomDialog('action.affinity')?.open).toBe(true)
  })

  test('nodes that cannot be read leave the form without the count, and say so', async () => {
    client.listResources.mockRejectedValue(new Error('boom'))
    const { wrapper } = await open()

    expect(wrapper.find('[data-testid="affinity-selector-row"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="affinity-fit"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="affinity-nodes-note"]').text()).toContain('could not be read')
  })

  test('Enter on a focused button presses it instead of applying', async () => {
    await open()
    expect(keyboard.options?.enterOnFocusedButton).toBe('click')
  })

  test('an empty group is not counted and enables nothing', async () => {
    const { wrapper } = await open()
    await wrapper.get('[data-testid="affinity-add-required"]').trigger('click')

    expect(wrapper.get('[data-testid="affinity-fit"]').text()).toContain('Pods can run on 1 of 3 nodes')
    expect(applyButton(wrapper).attributes('disabled')).toBeDefined()
  })

  test('a DaemonSet counts the tolerations its controller adds and says no pods run', async () => {
    client.getManifest.mockResolvedValue({ manifest: JSON.stringify({ spec: { template: { spec: { nodeSelector: { disktype: 'nvme' } } } } }) })
    client.listResources.mockResolvedValue({
      items: [node('n1', { disktype: 'ssd' }, { unschedulable: true })], continueToken: '',
    })
    const { wrapper } = await open('apps.daemonsets')
    expect(wrapper.get('[data-testid="affinity-fit"]').text()).toContain('No node fits: the DaemonSet will run no pods.')

    await wrapper.get('[aria-label="Remove the label"]').trigger('click')
    expect(wrapper.get('[data-testid="affinity-fit"]').text()).toContain('Pods can run on 1 of 1 node')
  })

  test('a slow read of the workload left behind never fills the next one', async () => {
    const slow = deferred<{ manifest: string }>()
    client.getManifest.mockReturnValueOnce(slow.promise)
    const store = useActionDialogsStore()
    const wrapper = mount(AffinityDialog, { global: { stubs } })
    void store.showCustomDialog('action.affinity', { resource: ref_('a') })
    await flushPromises()
    store.closeCustomDialog('action.affinity')
    client.getManifest.mockResolvedValueOnce({ manifest: JSON.stringify({ spec: { template: { spec: { nodeSelector: { pool: 'b' } } } } }) })
    void store.showCustomDialog('action.affinity', { resource: ref_('b') })
    await flushPromises()
    slow.resolve({ manifest: JSON.stringify({ spec: { template: { spec: { nodeSelector: { pool: 'a' } } } } }) })
    await flushPromises()

    const inputs = wrapper.get('[data-testid="affinity-selector-row"]').findAll('input')
    expect((inputs[1].element as HTMLInputElement).value).toBe('b')
  })

  test('a patch finishing after the dialog moved on does not touch the next opening', async () => {
    const slow = deferred<object>()
    client.patchResource.mockResolvedValueOnce({}).mockReturnValueOnce(slow.promise)
    const { wrapper, store } = await open()
    await wrapper.get('[aria-label="Remove the label"]').trigger('click')
    await applyButton(wrapper).trigger('click')
    await flushPromises()
    store.closeCustomDialog('action.affinity')
    const next = store.showCustomDialog('action.affinity', { resource: ref_('other') })
    await flushPromises()
    slow.resolve({})
    await flushPromises()

    expect(store.getCustomDialog('action.affinity')?.open).toBe(true)
    expect(applyButton(wrapper).attributes('disabled')).toBeDefined()
    store.closeCustomDialog('action.affinity')
    expect(await next).toBeNull()
  })
})
