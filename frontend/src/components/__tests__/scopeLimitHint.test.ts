/**
 * scopeLimitHint.test.ts — the text of the limit hint: an admin
 * gets the variable — and a link to the deployment's settings only where an
 * extension names them (hubSettingsLink) —, a Server user the advice to ask
 * the VorPilot admin, and a Desktop user — where the limit applies too, but
 * nobody administers it — only what they can do themselves.
 */
import { describe, it, expect, vi, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { useExtension } from '@/test/extension'

const platform = vi.hoisted(() => ({ desktop: false }))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => platform.desktop, isMac: () => false }))

import ScopeLimitHint from '../ScopeLimitHint.vue'

const RouterLink = { props: ['to'], template: '<a :data-to="to" data-testid="scope-limit-hint-link"><slot /></a>' }

async function popover(props: { kind: 'namespaces' | 'candidates'; admin: boolean; limit?: number }) {
  const wrapper = mount(ScopeLimitHint, { props, attachTo: document.body, global: { stubs: { RouterLink } } })
  await wrapper.find('[data-testid="scope-limit-hint"]').trigger('click')
  const text = document.body.textContent ?? ''
  const link = document.body.querySelector('[data-testid="scope-limit-hint-link"]')
  const result = { text, linkTo: link?.getAttribute('data-to') ?? null, linkText: link?.textContent?.trim() ?? null }
  wrapper.unmount()
  return result
}

const popoverText = async (props: Parameters<typeof popover>[0]) => (await popover(props)).text

describe('ScopeLimitHint', () => {
  afterEach(() => {
    platform.desktop = false
  })

  it('an admin is told the variable and its value — no link with the core alone', async () => {
    const hint = await popover({ kind: 'namespaces', admin: true, limit: 50 })
    expect(hint.text).toContain('Limited by SCOUT_ACCESS_SCOPE_MAX_NAMESPACES (50)')
    expect(hint.linkTo).toBeNull()
  })

  describe('with an extension naming the settings page', () => {
    useExtension({ hubSettingsLink: { to: '/ext/settings', label: 'Ext settings' } })

    it('an admin gets its link', async () => {
      const hint = await popover({ kind: 'candidates', admin: true })
      expect(hint.text).toContain('Limited by SCOUT_ACCESS_SCOPE_MAX_CANDIDATES')
      expect(hint).toMatchObject({ linkTo: '/ext/settings', linkText: 'Ext settings' })
    })

    it('anybody else does not', async () => {
      expect((await popover({ kind: 'namespaces', admin: false, limit: 50 })).linkTo).toBeNull()
    })
  })

  it('a Server user is told to ask the VorPilot admin', async () => {
    const namespaces = await popoverText({ kind: 'namespaces', admin: false, limit: 50 })
    expect(namespaces).toContain('the first 50 of the namespaces you can read')
    expect(namespaces).toContain('ask your VorPilot admin to raise the limit')
    expect(await popoverText({ kind: 'candidates', admin: false })).toContain('Ask your VorPilot admin to raise the limit')
  })

  it('a Desktop user gets no admin to ask', async () => {
    platform.desktop = true
    const namespaces = await popoverText({ kind: 'namespaces', admin: false, limit: 50 })
    expect(namespaces).toContain('Choose a namespace in the selector to see its resources.')
    expect(namespaces).not.toContain('admin')
    const candidates = await popoverText({ kind: 'candidates', admin: false })
    expect(candidates).toContain('Some namespaces you can read may be missing from this list.')
    expect(candidates).not.toContain('admin')
  })
})
