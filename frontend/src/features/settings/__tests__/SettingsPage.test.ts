/**
 * SettingsPage.test.ts - Unit tests for SettingsPage component.
 *
 * Tests:
 * 1. Renders without errors
 * 2. Back button is present with correct text and Esc hint
 * 3. Back button click calls router.back()
 * 4. Settings heading is rendered
 * 5. An extension's Settings sections render
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, type VueWrapper } from '@vue/test-utils'
import { installExtension, resetExtension } from '@/extensions/registry'

// Mock vue-router
const mockBack = vi.fn()
const mockPush = vi.fn()
vi.mock('vue-router', () => ({
  useRouter: () => ({ back: mockBack, push: mockPush }),
  useRoute: () => ({
    params: {},
    query: {},
    meta: { hasBackNav: true },
  }),
}))

// Mock settings store
vi.mock('@/stores/settingsStore', () => ({
  useSettingsStore: () => ({
    getEffectiveGrpcUrl: () => 'http://localhost:8080',
    setGrpcUrl: vi.fn(),
    maxDownloadSize: 100 * 1024 * 1024,
    setMaxDownloadSize: vi.fn(),
  }),
}))

// Mock platform detection (SettingsPage uses isDesktopMode, KubeconfigSection reloadApp)
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...await importOriginal<typeof import('@/composables/usePlatform')>(),
  isDesktopMode: () => false,
  reloadApp: vi.fn(),
}))


// Stubs for UI components (SettingsPage's own children) that require context.
const componentStubs = {
  Collapsible: { template: '<div class="collapsible"><slot /></div>' },
  CollapsibleTrigger: { template: '<div class="collapsible-trigger"><slot /></div>' },
  CollapsibleContent: { template: '<div class="collapsible-content"><slot /></div>' },
  Input: { template: '<input />', props: ['modelValue'] },
  Button: { template: '<button><slot /></button>', props: ['disabled', 'variant'] },
  LabelColumnsSection: { template: '<div class="label-columns" />' },
}

// Lazy import to get the component after mocks
const SettingsPage = () => import('@/features/settings/SettingsPage.vue')

describe('SettingsPage', () => {
  let wrapper: VueWrapper | undefined

  beforeEach(() => {
    mockBack.mockClear()
    mockPush.mockClear()
  })

  afterEach(() => {
    // Clean up the mounted wrapper between cases to stay hermetic.
    wrapper?.unmount()
    wrapper = undefined
  })

  test('renders without error', async () => {
    const mod = await SettingsPage()
    wrapper = mount(mod.default, {
      global: { stubs: componentStubs },
    })
    expect(wrapper.exists()).toBe(true)
  })

  test("renders the extension's sections, none without one", async () => {
    const mod = await SettingsPage()
    wrapper = mount(mod.default, { global: { stubs: componentStubs } })
    expect(wrapper.find('.extension-section').exists()).toBe(false)
    wrapper.unmount()

    installExtension({ settingsSections: [{ template: '<div class="extension-section" />' }] })
    try {
      wrapper = mount(mod.default, { global: { stubs: componentStubs } })
      expect(wrapper.find('.extension-section').exists()).toBe(true)
    } finally {
      resetExtension()
    }
  })

  test('renders Settings heading', async () => {
    const mod = await SettingsPage()
    wrapper = mount(mod.default, {
      global: { stubs: componentStubs },
    })
    expect(wrapper.find('h1').text()).toBe('Settings')
  })

  test('renders back button with "Back" text', async () => {
    const mod = await SettingsPage()
    wrapper = mount(mod.default, {
      global: { stubs: componentStubs },
    })
    const backBtn = wrapper.find('.back-btn')
    expect(backBtn.exists()).toBe(true)
    expect(backBtn.text()).toContain('Back')
  })

  test('back button contains Esc keyboard hint', async () => {
    const mod = await SettingsPage()
    wrapper = mount(mod.default, {
      global: { stubs: componentStubs },
    })
    const kbd = wrapper.find('.back-btn .kbd')
    expect(kbd.exists()).toBe(true)
    expect(kbd.text()).toBe('Esc')
  })

  test('clicking back button calls router.back()', async () => {
    const mod = await SettingsPage()
    wrapper = mount(mod.default, {
      global: { stubs: componentStubs },
    })
    const backBtn = wrapper.find('.back-btn')
    await backBtn.trigger('click')
    expect(mockBack).toHaveBeenCalledOnce()
  })
})
