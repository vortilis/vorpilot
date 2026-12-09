/**
 * WhatsNewHistory.test.ts — Settings → About → What's new: every release up
 * to the running one, newest first, the newest open; another opens on click,
 * whole (no dialog limits); a link opens its screen. The releases are a
 * fixture; the build's version is stubbed.
 */
import { mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import WhatsNewHistory from '../WhatsNewHistory.vue'

const push = vi.fn()
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))
vi.mock('../releases', () => ({
  RELEASES: [
    { version: '99.0.0', items: [{ title: 'From the future', text: 'Not out yet.', icon: 'Sparkles' }], also: [] },
    {
      version: '0.0.2',
      items: Array.from({ length: 7 }, (_, i) => ({ title: `Item ${i}`, text: 'Text.', icon: 'Sparkles' })),
      also: ['a fix'],
    },
    { version: '0.0.1', items: [{ title: 'Kubeconfig page', text: 'Files.', screen: 'kubeconfig' }], also: [] },
  ],
}))

describe('WhatsNewHistory', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    push.mockClear()
    vi.stubEnv('VITE_APP_VERSION', '0.0.2')
  })
  afterEach(() => vi.unstubAllEnvs())

  const shown = () => mount(WhatsNewHistory)

  test('lists the releases up to this version, newest first, this one open and whole', () => {
    const wrapper = shown()
    const headers = wrapper.findAll('button[aria-expanded]')
    expect(headers.map(h => h.text())).toEqual(['0.0.2this version', '0.0.1'])
    expect(headers[0].attributes('aria-expanded')).toBe('true')
    expect(wrapper.findAll('[data-testid="whats-new-item"]')).toHaveLength(7)
    expect(wrapper.text()).toContain('a fix')
    expect(wrapper.text()).not.toContain('From the future')
  })

  test('a build without a version lists every release', () => {
    vi.stubEnv('VITE_APP_VERSION', 'dev')
    expect(shown().findAll('button[aria-expanded]')).toHaveLength(3)
  })

  test('another release opens on click and its link opens the screen', async () => {
    const wrapper = shown()
    await wrapper.get('[data-testid="whats-new-history-0.0.1"]').trigger('click')
    await wrapper.findAll('[data-testid="whats-new-go"]').at(-1)!.trigger('click')
    expect(push).toHaveBeenCalledWith('/kubeconfig')
  })
})
