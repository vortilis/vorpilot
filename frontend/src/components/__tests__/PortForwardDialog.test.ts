// PortForwardDialog.test.ts — the dialog's seam for remote port-forward:
// once a remote session exists its body is the extension's panel,
// handed the session and the cluster; the core says nothing about the helper.
// What the panel does (handing the session over, its states) is tested with
// the extension.
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import { describe, expect, test, vi } from 'vitest'
import PortForwardDialog from '../PortForwardDialog.vue'
import { usePortForwardStore } from '@/stores/portForwardStore'
import { installExtension, resetExtension } from '@/extensions/registry'
import { fakePortForwardHelper } from '@/test/extension'

const mockScoutClient = vi.hoisted(() => ({
  canPortForward: vi.fn(),
  getExposedPorts: vi.fn(),
  createPortForward: vi.fn(),
  listPortForwardSessions: vi.fn(),
  closePortForwardSession: vi.fn(),
  checkLocalPortAvailable: undefined,
}))

vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => mockScoutClient,
  isWailsMode: false,
}))

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: () => ({ dialogRef: ref(null) }),
}))

const passthrough = { template: '<div><slot /></div>' }
const button = {
  emits: ['click'],
  template: '<button @click="$emit(\'click\')"><slot /></button>',
}

const RemotePanel = defineComponent({
  props: { session: { type: Object, required: true }, clusterId: { type: String, required: true } },
  template: '<section data-testid="remote-panel">{{ session.sessionId }} on {{ clusterId }}</section>',
})

function remoteResult() {
  return {
    sessionId: 'pf-remote',
    mode: 'remote' as const,
    localPort: 8080,
    token: 'temporary-token',
    serverAddress: 'grpcs://vorp.example.test:443',
    expiresIn: 300,
  }
}

async function mountAndForward() {
  mockScoutClient.canPortForward.mockResolvedValue({ canForward: true })
  mockScoutClient.getExposedPorts.mockResolvedValue([{ port: 80, protocol: 'TCP' }])
  mockScoutClient.createPortForward.mockResolvedValue(remoteResult())
  const store = usePortForwardStore()
  const wrapper = mount(PortForwardDialog, {
    props: {
      open: true,
      clusterId: 'cluster-1',
      namespace: 'default',
      targetType: 'service',
      targetName: 'web',
      createSession: ({ targetPort, localPort }) => store.createSession({
        clusterId: 'cluster-1', namespace: 'default', targetType: 'service', targetName: 'web',
        targetPort, localPort,
      }),
    },
    global: {
      stubs: {
        Dialog: passthrough, DialogContent: passthrough, DialogDescription: passthrough,
        DialogFooter: passthrough, DialogHeader: passthrough, DialogTitle: passthrough,
        Button: button, Input: passthrough, KeyboardHint: passthrough, Label: passthrough,
        RadioGroup: passthrough, RadioGroupItem: passthrough,
      },
    },
  })
  await flushPromises()
  const hint = wrapper.text()
  const forward = wrapper.findAll('button').find((item) => item.text().includes('Forward'))
  await forward!.trigger('click')
  await flushPromises()
  return { wrapper, store, hint }
}

describe('PortForwardDialog remote session', () => {
  test('shows the extension’s panel with the session and the cluster, and Done', async () => {
    installExtension({ portForward: fakePortForwardHelper({ dialogPanel: RemotePanel }) })
    try {
      const { wrapper, store, hint } = await mountAndForward()
      expect(hint).toContain('Checked when the port forward opens')
      expect(wrapper.get('[data-testid="remote-panel"]').text()).toBe('pf-remote on cluster-1')
      expect(wrapper.text()).toContain('Port Forward')
      expect(wrapper.text()).toContain('Done')
      expect(wrapper.findAll('button').some((item) => item.text().includes('Forward') && !item.text().includes('Done'))).toBe(false)
      expect(wrapper.text()).not.toMatch(/vorpf/i)
      wrapper.unmount()
      store.cleanup()
    } finally {
      resetExtension()
    }
  })

  test('without a panel a remote session is only acknowledged', async () => {
    installExtension({ portForward: fakePortForwardHelper() })
    try {
      const { wrapper, store } = await mountAndForward()
      expect(wrapper.text()).toContain('The port forward was created for a local helper.')
      expect(wrapper.find('[data-testid="remote-panel"]').exists()).toBe(false)
      wrapper.unmount()
      store.cleanup()
    } finally {
      resetExtension()
    }
  })
})
