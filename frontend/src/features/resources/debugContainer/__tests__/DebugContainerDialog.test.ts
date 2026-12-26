/**
 * DebugContainerDialog.test.ts — the flow of the dialog: what it sends, the
 * terminal it opens once the container runs, a container that did not start, a
 * pod or a stream lost while waiting, a refusal, a second Enter, a form changed
 * while the request runs, and an answer that comes after the dialog is gone.
 * The live pod, the client and the panel are mocks.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { ref, shallowRef } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'

const live = { resource: shallowRef<unknown>(null), status: ref('loading'), error: ref<string | null>(null) }
vi.mock('@/composables/useResourceDetailLive', () => ({ useResourceDetailLive: () => live }))
const client = vi.hoisted(() => ({ addDebugContainer: vi.fn() }))
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => client }))
const panel = vi.hoisted(() => ({ openExecTab: vi.fn() }))
vi.mock('@/stores/bottomPanelStore', () => ({ useBottomPanelStore: () => panel }))
const notes = vi.hoisted(() => ({ addNotification: vi.fn() }))
vi.mock('@/stores/notificationStore', () => ({ useNotificationStore: () => notes }))
const keyboard = vi.hoisted(() => ({ onConfirm: () => {} }))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: (options: { onConfirm: () => void }) => {
    keyboard.onConfirm = options.onConfirm
    return { dialogRef: ref(null) }
  },
}))
const stored = vi.hoisted(() => ({ key: 'vorp:debug-image' as string | null, admin: undefined as string | undefined }))
vi.mock('@/composables/useUserScopedKey', () => ({ useUserScopedKey: () => ({ get value() { return stored.key } }) }))
vi.mock('@/services/runtimeConfig', () => ({ runtimeConfig: { get: () => stored.admin } }))

import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import DebugContainerDialog from '../DebugContainerDialog.vue'

const slot = { template: '<div><slot /></div>' }
const stubs = {
  Dialog: slot, DialogContent: slot, DialogHeader: slot, DialogTitle: slot, DialogDescription: slot, DialogFooter: slot,
  ChoiceMenu: { name: 'ChoiceMenu', props: ['modelValue', 'name', 'options'], emits: ['update:modelValue'], template: '<span :data-choice="name">{{ modelValue }}</span>' },
  KubectlEquivalent: { props: ['commands'], template: '<pre data-testid="kubectl">{{ commands.join() }}</pre>' },
}
const resource = { uid: '', clusterId: 'c', namespace: 'shop', name: 'web-0', resourceType: 'pods' }

function podShows({ uid = 'u1', app = { running: {} } as object, debug = {} as Record<string, object>, spec = {} } = {}) {
  live.resource.value = {
    metadata: { uid },
    spec: { containers: [{ name: 'app' }], ephemeralContainers: Object.keys(debug).map(name => ({ name })), ...spec },
    status: {
      containerStatuses: [{ name: 'app', state: app }],
      ephemeralContainerStatuses: Object.entries(debug).map(([name, state]) => ({ name, state })),
    },
  }
  live.status.value = 'success'
}

let wrapper: VueWrapper
async function open(container?: string) {
  wrapper = mount(DebugContainerDialog, { props: { resource, container }, global: { stubs } })
  await flushPromises()
}
const choice = (name: string) => wrapper.find(`[data-choice="${name}"]`).text()
async function pick(name: string, value: string) {
  wrapper.findAllComponents({ name: 'ChoiceMenu' }).find(c => c.props('name') === name)!.vm.$emit('update:modelValue', value)
  await flushPromises()
}
const start = () => wrapper.find('[data-testid="debug-add"]').trigger('click')
const noteTitles = () => notes.addNotification.mock.calls.map(([n]) => (n as { title: string }).title)

describe('DebugContainerDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
    localStorage.clear()
    stored.key = 'vorp:debug-image'
    stored.admin = undefined
    live.resource.value = null
    live.status.value = 'loading'
    live.error.value = null
    client.addDebugContainer.mockResolvedValue({ containerName: 'debugger-a', podUid: 'u1', appliedProfile: 'baseline' })
  })
  afterEach(() => wrapper?.unmount())

  it('sends the form and opens a terminal once the container runs', async () => {
    podShows()
    await open()
    const resolved = vi.spyOn(useActionDialogsStore(), 'resolveCustomDialog')
    expect(wrapper.find('[data-testid="kubectl"]').text())
      .toContain('debug -it pods/web-0 --image=busybox:1.37 --target=app --profile=general -n shop')
    await start()
    await flushPromises()
    expect(client.addDebugContainer).toHaveBeenCalledWith({
      clusterId: 'c', namespace: 'shop', podName: 'web-0', image: 'busybox:1.37', targetContainer: 'app',
      profile: 'automatic', lifetimeSeconds: 3600,
    })
    expect(wrapper.find('[data-testid="debug-start"]').text()).toContain('Starting debugger-a (Root, no extra permissions)')
    expect(panel.openExecTab).not.toHaveBeenCalled()

    podShows({ debug: { 'debugger-a': { running: {} } } })
    await flushPromises()
    expect(panel.openExecTab).toHaveBeenCalledWith({ clusterId: 'c', namespace: 'shop', name: 'web-0', kind: 'pods', container: 'debugger-a' })
    expect(resolved).toHaveBeenCalledWith('action.debug', { containerName: 'debugger-a' })
    expect(noteTitles()).toEqual(['Debug container started'])
  })

  it('opened from a failing container starts without a target, and keeps that when it comes up for a moment', async () => {
    podShows({ app: { waiting: { reason: 'CrashLoopBackOff' } } })
    await open('app')
    expect(choice('Target container')).toBe('')
    expect(wrapper.find('[data-testid="debug-target-note"]').text()).toContain('app is not running')
    podShows()
    await flushPromises()
    expect(choice('Target container')).toBe('')
    await start()
    expect(client.addDebugContainer).toHaveBeenCalledWith(expect.objectContaining({ targetContainer: undefined }))
  })

  it('does not start with a target that stopped meanwhile', async () => {
    podShows()
    await open()
    podShows({ app: { terminated: { exitCode: 1 } } })
    await flushPromises()
    expect(wrapper.find('[data-testid="debug-target-note"]').text()).toContain('app is not running now')
    keyboard.onConfirm()
    expect(client.addDebugContainer).not.toHaveBeenCalled()
  })

  it('adds one container however often Enter is pressed', async () => {
    podShows()
    await open()
    keyboard.onConfirm()
    keyboard.onConfirm()
    await flushPromises()
    keyboard.onConfirm()
    await flushPromises()
    expect(client.addDebugContainer).toHaveBeenCalledTimes(1)
  })

  it('shows why the container waits, and offers another one after it ended', async () => {
    podShows()
    await open()
    await start()
    await flushPromises()
    podShows({ debug: { 'debugger-a': { waiting: { reason: 'ErrImagePull', message: 'not found' } } } })
    await flushPromises()
    expect(wrapper.find('[data-testid="debug-waiting"]').text()).toContain('ErrImagePull: not found')

    podShows({ debug: { 'debugger-a': { terminated: { exitCode: 128, reason: 'StartError' } } } })
    await flushPromises()
    expect(panel.openExecTab).not.toHaveBeenCalled()
    await wrapper.find('[data-testid="debug-start-over"]').trigger('click')
    expect(wrapper.find('[data-testid="debug-form"]').exists()).toBe(true)
  })

  it('stops waiting when the pod is replaced', async () => {
    podShows()
    await open()
    await start()
    await flushPromises()
    podShows({ uid: 'u2' })
    await flushPromises()
    expect(wrapper.find('[data-testid="debug-start"]').text()).toContain('deleted or replaced')
  })

  it('stops waiting for a pod that was gone from the stream before the answer came', async () => {
    let answer: (value: unknown) => void = () => {}
    client.addDebugContainer.mockReturnValue(new Promise(resolve => { answer = resolve }))
    podShows()
    await open()
    await start()
    live.resource.value = null
    await flushPromises()
    answer({ containerName: 'debugger-a', podUid: 'u1', appliedProfile: 'general' })
    await flushPromises()
    expect(wrapper.find('[data-testid="debug-start"]').text()).toContain('deleted or replaced')
  })

  it('says when the start can no longer be followed', async () => {
    podShows()
    await open()
    await start()
    await flushPromises()
    live.error.value = 'pods is forbidden'
    await flushPromises()
    expect(wrapper.find('[data-testid="debug-lost"]').text()).toContain('pods is forbidden')
  })

  it('sends nothing while the form is hidden behind an error of the stream', async () => {
    podShows()
    await open()
    live.error.value = 'pods is forbidden'
    await flushPromises()
    keyboard.onConfirm()
    expect(client.addDebugContainer).not.toHaveBeenCalled()
  })

  it('tells the lifetime that was sent, not one picked while the request ran', async () => {
    let answer: (value: unknown) => void = () => {}
    client.addDebugContainer.mockReturnValue(new Promise(resolve => { answer = resolve }))
    podShows()
    await open()
    await start()
    await pick('Ends after', '28800')
    answer({ containerName: 'debugger-a', podUid: 'u1', appliedProfile: 'general' })
    await flushPromises()
    podShows({ debug: { 'debugger-a': { running: {} } } })
    await flushPromises()
    expect(client.addDebugContainer).toHaveBeenCalledWith(expect.objectContaining({ lifetimeSeconds: 3600 }))
    expect(notes.addNotification.mock.calls[0][0]).toMatchObject({ message: expect.stringContaining('Ends in 1 hour') })
  })

  it('keeps the advice of a refusal when the user follows it', async () => {
    client.addDebugContainer.mockRejectedValue(new Error('pods "web-0" is forbidden: violates PodSecurity "baseline:latest"'))
    podShows()
    await open()
    await pick('Profile', 'general')
    await start()
    await flushPromises()
    await pick('Profile', 'automatic')
    expect(wrapper.find('[data-testid="debug-refusal"]').text()).toContain('Choose Automatic or Restricted')
  })

  it('explains a refusal and keeps the form', async () => {
    client.addDebugContainer.mockRejectedValue(new Error('rpc error: code = PermissionDenied desc = pods "web-0" is forbidden: violates PodSecurity "restricted:latest"'))
    podShows()
    await open()
    await start()
    await flushPromises()
    const text = wrapper.find('[data-testid="debug-refusal"]').text()
    expect(text).toContain('The pod itself does not meet')
    expect(text).not.toContain('rpc error')
    expect(wrapper.find('[data-testid="debug-form"]').exists()).toBe(true)
  })

  it('tells the outcome of a request it did not live to see', async () => {
    let answer: (value: unknown) => void = () => {}
    client.addDebugContainer.mockReturnValue(new Promise(resolve => { answer = resolve }))
    podShows()
    await open()
    await start()
    wrapper.unmount()
    answer({ containerName: 'debugger-a', podUid: 'u1', appliedProfile: 'general' })
    await flushPromises()
    expect(noteTitles()).toEqual(['Debug container added'])
    expect(panel.openExecTab).not.toHaveBeenCalled()
  })

  it('warns about a pod that shares the processes of its node', async () => {
    podShows({ spec: { hostPID: true } })
    await open()
    expect(wrapper.find('[data-testid="debug-node-warning"]').exists()).toBe(true)
  })

  describe('the image', () => {
    const image = () => (wrapper.find('[data-testid="debug-image"]').element as HTMLInputElement).value
    async function runWith(name: string) {
      await wrapper.find('[data-testid="debug-image"]').setValue(name)
      await start()
      await flushPromises()
      podShows({ debug: { 'debugger-a': { running: {} } } })
      await flushPromises()
      wrapper.unmount()
      podShows()
    }

    it('is the administrator\'s, until this person ran another one', async () => {
      stored.admin = 'registry.local/tools:1'
      podShows()
      await open()
      expect(image()).toBe('registry.local/tools:1')
      await runWith('nicolaka/netshoot')
      await open()
      expect(image()).toBe('nicolaka/netshoot')
    })

    it('follows the administrator again after the default was run', async () => {
      localStorage.setItem('vorp:debug-image', 'nicolaka/netshoot')
      podShows()
      await open()
      await runWith('busybox:1.37')
      stored.admin = 'registry.local/tools:1'
      await open()
      expect(image()).toBe('registry.local/tools:1')
    })
  })
})
