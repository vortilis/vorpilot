// KubectlEquivalent.test.ts — the "Same with kubectl" line: copying the
// commands, the context hint where the commands carry none, nothing for an
// action without an equivalent, and two dialogs whose line follows the form
// (the replica count of Scale, the force option of Delete).
import { mount, flushPromises } from '@vue/test-utils'
import { ref } from 'vue'
import { setActivePinia, createPinia } from 'pinia'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import KubectlEquivalent from '../KubectlEquivalent.vue'
import ScaleDialog from '../ScaleDialog.vue'
import DeleteConfirmDialog from '../DeleteConfirmDialog.vue'
import LabelDialog from '../LabelDialog.vue'

const clipboard = vi.hoisted(() => ({ copyToClipboard: vi.fn(async () => true) }))
vi.mock('@/utils/clipboard', () => clipboard)
const manifest = vi.hoisted(() => ({ labels: {} as Record<string, string> }))
vi.mock('@/composables/useManifest', async () => {
  const { ref } = await import('vue')
  return {
    useManifest: () => {
      const resource = ref<Record<string, unknown> | null>(null)
      return {
        resource, isLoading: ref(false), error: ref(null), reset: () => { resource.value = null },
        fetch: async () => { resource.value = { metadata: { labels: { ...manifest.labels } } } },
      }
    },
  }
})
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))

const slot = { template: '<div><slot /></div>' }
const stubs = { Dialog: slot, DialogContent: slot, DialogHeader: slot, DialogTitle: slot, DialogDescription: slot, DialogFooter: slot }
const text = (wrapper: ReturnType<typeof mount>) => wrapper.get('[data-testid="kubectl-equivalent-text"]').text()

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
})

describe('KubectlEquivalent', () => {
  test('copies every command, one per line', async () => {
    const wrapper = mount(KubectlEquivalent, { props: { commands: ['kubectl a', 'kubectl b'], withContext: true } })
    await wrapper.get('[data-testid="kubectl-equivalent-copy"]').trigger('click')
    await flushPromises()
    expect(clipboard.copyToClipboard).toHaveBeenCalledWith('kubectl a\nkubectl b')
    expect(wrapper.get('[data-testid="kubectl-equivalent-copy"]').text()).toBe('Copied')
    expect(wrapper.text()).not.toContain('context of your kubeconfig')
  })

  test('says where to run a command without --context, and shows nothing without commands', () => {
    expect(mount(KubectlEquivalent, { props: { commands: ['kubectl a'], withContext: false } }).text()).toContain('context of your kubeconfig')
    expect(mount(KubectlEquivalent, { props: { commands: [], withContext: false } }).find('[data-testid="kubectl-equivalent"]').exists()).toBe(false)
  })
})

describe('dialogs', () => {
  test('Scale follows the replica count', async () => {
    const wrapper = mount(ScaleDialog, {
      props: {
        open: true, clusterId: 'c', namespace: 'web', resourceType: 'deployments',
        resources: [{ uid: '1', name: 'api', namespace: 'web', resourceType: 'apps.deployments', clusterId: 'c', replicas: 2 }],
      },
      global: { stubs },
    })
    expect(text(wrapper)).toBe('kubectl scale deployments.apps/api --replicas=0 -n web')
    await wrapper.get('input[type="number"]').setValue('4')
    expect(text(wrapper)).toBe('kubectl scale deployments.apps/api --replicas=4 -n web')
  })

  test('Delete follows the force option', async () => {
    const wrapper = mount(DeleteConfirmDialog, {
      props: {
        open: true, resourceType: 'pods', resourceNames: ['p-1'],
        kubectlTargets: [{ clusterId: 'c', kind: 'pods', name: 'p-1', namespace: 'web' }],
      },
      global: { stubs },
    })
    expect(text(wrapper)).toBe('kubectl delete pods/p-1 --grace-period=30 -n web')
    await wrapper.get('#force-delete').trigger('click')
    expect(text(wrapper)).toBe('kubectl delete pods/p-1 --grace-period=0 --force -n web')
  })

  test('Labels: a label removed and added again is set, not removed — in the command and on Confirm', async () => {
    manifest.labels = { tier: 'front', keep: 'yes' }
    const wrapper = mount(LabelDialog, {
      props: {
        open: true, clusterId: 'c', namespace: 'web', resourceType: 'pods', resourceNames: ['p-1'],
        kubectlTargets: [{ clusterId: 'c', kind: 'pods', name: 'p-1', namespace: 'web' }],
      },
      global: { stubs },
    })
    await flushPromises()
    // Typing an unchanged existing label is no change at all.
    const inputs = () => wrapper.findAll('input[type="text"]')
    const keyInput = () => inputs().find(i => i.attributes('placeholder') === 'key')!
    const valueInput = () => inputs().find(i => i.attributes('placeholder') === 'value' && i.classes().includes('flex-1') && !i.classes().includes('h-7'))!
    await keyInput().setValue('keep')
    await valueInput().setValue('yes')
    expect(wrapper.find('[data-testid="kubectl-equivalent"]').exists()).toBe(false)
    await keyInput().setValue('')
    await valueInput().setValue('')

    // Remove "tier", then add it again with a new value.
    const removeTier = wrapper.findAll('button').find(b => b.element.closest('div')?.textContent?.includes('tier'))!
    await removeTier.trigger('click')
    expect(text(wrapper)).toBe('kubectl label pods/p-1 tier- --overwrite -n web')
    await keyInput().setValue('tier')
    await valueInput().setValue('back')
    expect(text(wrapper)).toBe('kubectl label pods/p-1 tier=back --overwrite -n web')

    await wrapper.findAll('button').find(b => b.text().startsWith('Apply Labels'))!.trigger('click')
    expect(wrapper.emitted('confirm')?.[0]).toEqual([{ tier: 'back' }, []])
  })
})
