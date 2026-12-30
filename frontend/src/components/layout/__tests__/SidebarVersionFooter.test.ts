/**
 * SidebarVersionFooter.test.ts — the sidebar version line.
 *
 * Coverage:
 * - Desktop: "VorPilot · vX" — no edition label, lock or trial badge; the
 *   text leads to Settings → About → What's new
 * - Server: useAppEdition's edition label ("Server CE" for the core alone, an
 *   extension's own otherwise), or the edition source's footer label in its
 *   tone (a trial's days left come from the extension's edition source,
 *   tested there)
 *
 * Mock strategy: reactive() object for useAppEdition's refs.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { reactive } from 'vue'
import SidebarVersionFooter from '@/components/layout/SidebarVersionFooter.vue'
import type { FooterTone } from '@/extensions/types'

const mockEditionState = reactive<{
  editionLabel: string
  footerLabel: { text: string; tone: FooterTone } | null
}>({
  editionLabel: 'Server CE',
  footerLabel: null,
})

const platform = vi.hoisted(() => ({ desktop: false }))

vi.mock('@/composables/useAppEdition', () => ({
  useAppEdition: () => ({
    editionLabel: { get value() { return mockEditionState.editionLabel } },
    footerLabel: { get value() { return mockEditionState.footerLabel } },
  }),
}))

vi.mock('@/composables/usePlatform', () => ({
  isDesktopMode: () => platform.desktop,
}))

vi.mock('@/components/updater/UpdateIndicator.vue', () => ({
  default: { template: '<div class="update-indicator-stub" />' },
}))

const push = vi.hoisted(() => vi.fn())
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))

const version = `v${import.meta.env.VITE_APP_VERSION ?? 'dev'}`

beforeEach(() => {
  platform.desktop = false
  mockEditionState.editionLabel = 'Server CE'
  mockEditionState.footerLabel = null
})

function mountFooter() {
  return mount(SidebarVersionFooter)
}

describe('Desktop (free, no license)', () => {
  beforeEach(() => {
    platform.desktop = true
    mockEditionState.editionLabel = ''
  })

  test('"VorPilot · vX" with no edition label', () => {
    const text = mountFooter().text()
    expect(text).toContain(`VorPilot · ${version}`)
    expect(text).not.toMatch(/Free|Pro|Trial|Desktop/)
  })

  test('no lock button and the update indicator stays', () => {
    const wrapper = mountFooter()
    expect(wrapper.find('button[title="Activate license"]').exists()).toBe(false)
    expect(wrapper.find('.update-indicator-stub').exists()).toBe(true)
  })

  test('the version leads to Settings → About → What\'s new', async () => {
    await mountFooter().get('[data-testid="sidebar-version-whats-new"]').trigger('click')
    expect(push).toHaveBeenCalledWith({ path: '/settings', query: { section: 'whats-new' } })
  })
})

describe('Server editionLabel', () => {
  test('"Server CE" → "VorPilot Server CE · vX"', () => {
    const footer = mountFooter()
    expect(footer.text()).toContain(`VorPilot Server CE · ${version}`)
    expect(footer.get('span').attributes('title')).toBe(`VorPilot Server CE · ${version}`)
  })

  test('an extension\'s label is shown as given', () => {
    mockEditionState.editionLabel = 'Ext Edition'
    expect(mountFooter().text()).toContain('VorPilot Ext Edition ·')
  })

  test('the source\'s footer label replaces the edition label', () => {
    mockEditionState.footerLabel = { text: 'Trial: 14d', tone: 'muted' }
    expect(mountFooter().text()).toContain('VorPilot Trial: 14d')
  })

  // useAppEdition gives no footer label without an edition label
  // (useAppEdition.core.test.ts); the footer only shows what it gets.
  test('no edition label (cold start) → no edition word, version still visible', () => {
    mockEditionState.editionLabel = ''
    mockEditionState.footerLabel = null
    const text = mountFooter().text()
    expect(text).toContain(`VorPilot · ${version}`)
    expect(mountFooter().find('span.truncate').classes()).toContain('text-muted-foreground')
  })

  test('no update indicator on Server', () => {
    expect(mountFooter().find('.update-indicator-stub').exists()).toBe(false)
  })
})

describe('labelColorClass', () => {
  test.each([
    ['muted', 'text-muted-foreground'],
    ['warning', 'text-status-warning'],
    ['error', 'text-status-error'],
  ] as [FooterTone, string][])('footer label tone %s → %s', (tone, cls) => {
    mockEditionState.footerLabel = { text: 'Trial: 3d', tone }
    expect(mountFooter().find('span.truncate').classes()).toContain(cls)
  })

  test('no footer label → muted', () => {
    expect(mountFooter().find('span.truncate').classes()).toContain('text-muted-foreground')
  })
})
