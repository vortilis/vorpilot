/**
 * NavPinnedReports.test.ts — pinned report shortcuts.
 *
 * A pinned report stays pinned but is hidden where it does not apply: Port
 * Forwards on Server CE, Cluster Health for non-admins.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { ref } from 'vue'
import { fakeIdentity, useExtension } from '@/test/extension'

const portForwardAvailable = ref(true)
const identity = fakeIdentity({ known: true, isAdmin: true })
useExtension({ identity: identity.source })

vi.mock('vue-router', () => ({
  useRouter: () => ({ push: vi.fn() }),
  useRoute: () => ({ name: '' }),
}))
vi.mock('@/composables/useAppEdition', () => ({
  useAppEdition: () => ({ portForwardAvailable }),
}))
vi.mock('@/stores/pinnedReportsStore', () => ({
  usePinnedReportsStore: () => ({
    pinnedList: ['permissions', 'port-forwards', 'cluster-health'],
    toggle: vi.fn(),
  }),
}))
vi.mock('@/stores/contextStore', () => ({
  buildReportPath: () => '/reports/x',
}))

import NavPinnedReports from '../NavPinnedReports.vue'

const stubs = {
  SidebarMenu: { template: '<div><slot /></div>' },
  SidebarMenuItem: { template: '<div><slot /></div>' },
  SidebarMenuButton: { template: '<button><slot /></button>', props: ['tooltip', 'isActive'] },
  SidebarMenuAction: { template: '<span><slot /></span>', props: ['showOnHover'] },
}

describe('NavPinnedReports', () => {
  beforeEach(() => {
    portForwardAvailable.value = true
    identity.facts.isAdmin = true
  })

  test('shows every pinned report where it applies', () => {
    const text = mount(NavPinnedReports, { global: { stubs } }).text()
    expect(text).toContain('Permissions')
    expect(text).toContain('Port Forwards')
    expect(text).toContain('Cluster Health')
  })

  test('hides a pinned Port Forwards on Server CE', () => {
    portForwardAvailable.value = false
    const text = mount(NavPinnedReports, { global: { stubs } }).text()
    expect(text).toContain('Permissions')
    expect(text).not.toContain('Port Forwards')
  })

  test('hides a pinned Cluster Health from a known non-admin, not while unknown', () => {
    identity.facts.isAdmin = false
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).not.toContain('Cluster Health')
    identity.facts.isAdmin = null
    expect(mount(NavPinnedReports, { global: { stubs } }).text()).toContain('Cluster Health')
  })
})
