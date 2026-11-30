/**
 * NavUser.extensionMenu.test.ts — the user menu's extension entries: the
 * items an installed extension adds (e.g. an admin page's entry) render
 * after Settings, and without an extension the menu has none; the identity's
 * note on where the groups come from shows under them. The dropdown and
 * sidebar primitives are slot-rendering stubs so the menu items render inline
 * under jsdom. The extension's own entry is tested with the extension.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import { createRouter, createMemoryHistory } from 'vue-router'

const { slotStub } = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const vue = require('vue')
  const slotStub = vue.defineComponent({
    setup(_: unknown, { slots }: { slots: Record<string, () => unknown> }) {
      return () => vue.h('div', slots.default ? slots.default() : [])
    },
  })
  return { slotStub }
})

vi.mock('@/components/ui/sidebar', () => ({
  SidebarMenu: slotStub, SidebarMenuButton: slotStub, SidebarMenuItem: slotStub,
  useSidebar: () => ({ isMobile: { value: false } }),
}))
vi.mock('@/components/ui/dropdown-menu', () => ({
  DropdownMenu: slotStub, DropdownMenuContent: slotStub, DropdownMenuGroup: slotStub,
  DropdownMenuItem: slotStub, DropdownMenuLabel: slotStub, DropdownMenuSeparator: slotStub,
  DropdownMenuTrigger: slotStub, DropdownMenuSub: slotStub, DropdownMenuSubTrigger: slotStub,
  DropdownMenuSubContent: slotStub, DropdownMenuPortal: slotStub,
}))
vi.mock('@/components/ui/avatar', () => ({ Avatar: slotStub, AvatarFallback: slotStub, AvatarImage: slotStub }))

import NavUser from '../NavUser.vue'
import { installExtension, resetExtension } from '@/extensions/registry'

async function mountMenu() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/', component: { template: '<div />' } }],
  })
  await router.push('/')
  await router.isReady()
  return mount(NavUser, {
    props: { user: { name: 'admin', email: 'admin@example.com', avatar: '' } },
    global: { plugins: [router] },
  })
}

describe('NavUser — extension entries', () => {
  beforeEach(() => setActivePinia(createPinia()))
  afterEach(() => resetExtension())

  it('has none without an extension', async () => {
    const wrapper = await mountMenu()
    expect(wrapper.find('.extension-entry').exists()).toBe(false)
  })

  it("shows the identity's note under the groups, and nothing without one", async () => {
    const facts = { perUser: true, user: 'a@example.com', groups: ['dev'], isAdmin: false, known: true }
    installExtension({ identity: () => ({ ...facts, groupsNote: 'Set by an administrator' }) })
    let wrapper = await mountMenu()
    expect(wrapper.get('[data-testid="nav-user-groups-note"]').text()).toBe('Set by an administrator')
    resetExtension()
    installExtension({ identity: () => facts })
    wrapper = await mountMenu()
    expect(wrapper.find('[data-testid="nav-user-groups-note"]').exists()).toBe(false)
  })

  it('shows the note with no groups at all, saying there are none', async () => {
    const facts = { perUser: true, user: 'a@example.com', groups: [], isAdmin: false, known: true }
    installExtension({ identity: () => ({ ...facts, groupsNote: 'Set by an administrator' }) })
    let wrapper = await mountMenu()
    expect(wrapper.get('[data-testid="nav-user-no-groups"]').text()).toBe('None')
    expect(wrapper.get('[data-testid="nav-user-groups-note"]').text()).toBe('Set by an administrator')
    resetExtension()
    installExtension({ identity: () => facts })
    wrapper = await mountMenu()
    expect(wrapper.find('[data-testid="nav-user-no-groups"]').exists()).toBe(false)
  })

  it("renders the extension's entries after Settings", async () => {
    installExtension({ userMenu: [{ template: '<div class="extension-entry">Extra</div>' }] })
    const wrapper = await mountMenu()
    const text = wrapper.text()
    expect(wrapper.find('.extension-entry').exists()).toBe(true)
    expect(text.indexOf('Settings')).toBeLessThan(text.indexOf('Extra'))
  })
})
