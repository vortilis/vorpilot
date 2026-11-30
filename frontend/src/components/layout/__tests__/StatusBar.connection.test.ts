/**
 * StatusBar.connection.test.ts — global connection-loss recolor.
 *
 * The active page publishes a connection-loss status to connectionStatusStore; StatusBar
 * recolors the whole bar (is-connection-alert) and shows the message, but ONLY for the
 * cluster currently in the route (stale-cluster guard).
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref, computed } from 'vue'
import StatusBar from '@/components/layout/StatusBar.vue'
import type { ConnectionStatus } from '@/stores/connectionStatusStore'

const mockStatus = ref<ConnectionStatus | null>(null)
const mockRouteParams = ref<Record<string, string>>({ cluster: 'prod' })

vi.mock('@/stores/connectionStatusStore', () => ({
  useConnectionStatusStore: () => ({ get current() { return mockStatus.value } }),
}))
vi.mock('vue-router', () => ({
  useRoute: () => ({ get params() { return mockRouteParams.value } }),
}))
vi.mock('@/stores/focusedResourceStore', () => ({
  useFocusedResourceStore: () => ({ isEnabled: ref(true), toggleEnabled: vi.fn() }),
}))
vi.mock('@/stores/bottomPanelStore', () => ({
  useBottomPanelStore: () => ({ isExpanded: ref(false), hasAnyTabs: ref(false), toggle: vi.fn(), openClusterShell: vi.fn() }),
}))
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ getCluster: () => null }),
}))
vi.mock('@/composables/keyboard/hotkeyRegistry', () => ({
  getHotkeyById: (id: string) => ({ keys: [], id }),
  formatHotkey: () => '?',
}))
vi.mock('@/composables/useBulkSyncProgress', () => ({
  useBulkSyncProgress: () => ({ activeSyncs: computed(() => []), hasActiveSyncs: computed(() => false) }),
  formatSyncProgressShort: () => '',
}))

const stubs = {
  NotificationBell: { template: '<div />' },
  FilterStatusBadges: { template: '<div />' },
  Tooltip: { template: '<div><slot /></div>' },
  TooltipTrigger: { template: '<div><slot /></div>', props: ['asChild'] },
  TooltipContent: { template: '<div><slot /></div>', props: ['side', 'sideOffset'] },
  Button: { template: '<button v-bind="$attrs"><slot /></button>', props: ['variant', 'disabled'] },
}

const mountBar = () => mount(StatusBar, { global: { stubs } })

describe('StatusBar — connection-loss recolor', () => {
  beforeEach(() => {
    mockStatus.value = null
    mockRouteParams.value = { cluster: 'prod' }
  })

  test('no status → normal bar, no alert class or message', () => {
    const w = mountBar()
    expect(w.find('footer').classes()).toContain('bg-muted/30')
    expect(w.find('footer').classes()).not.toContain('is-connection-alert')
  })

  test('status for the active cluster → recolors bar and shows the message', () => {
    mockStatus.value = { owner: 'resource-list', clusterId: 'prod', message: 'Connection lost — reconnecting…' }
    const w = mountBar()
    expect(w.find('footer').classes()).toContain('is-connection-alert')
    expect(w.find('footer').classes()).not.toContain('bg-muted/30')
    expect(w.text()).toContain('Connection lost — reconnecting…')
  })

  test('status for a DIFFERENT cluster → guarded out (no recolor / no message)', () => {
    mockStatus.value = { owner: 'resource-list', clusterId: 'staging', message: 'Connection lost — reconnecting…' }
    const w = mountBar()
    expect(w.find('footer').classes()).not.toContain('is-connection-alert')
    expect(w.text()).not.toContain('Connection lost')
  })
})
