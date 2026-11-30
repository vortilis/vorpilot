/**
 * NamespaceSelector.scope.test.ts — the selector of a user with
 * permissions in only some namespaces (Desktop and Server).
 *
 * Covers: the limited mode (label "All accessible namespaces", the "Add
 * namespace" editor, validation, chips with removal, added namespaces that are
 * not accessible listed apart, "Refresh access"), the scope read when the
 * selector opens, the full list of a user who may list namespaces with the
 * unreadable ones marked (R10), and on Server: no editor, unlisted namespaces
 * marked by unlistedNoAccess, Scout's problem shown. The component and
 * useNamespaceScope run for real over the real namespaceScopeStore; Scout is a
 * mocked client.
 *
 * Harness: shadcn Popover/Command/Sidebar stubbed to slot shells, as in
 * ClusterSwitcher.test.ts; the context and discovery stores are plain refs.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import type { NamespaceScope } from '@/services/adapters/types'
import { useExtension } from '@/test/extension'

const { makeSlotStub, makePopoverStub, makeCommandItemStub, makeButtonStub } = vi.hoisted(() => {
  // eslint-disable-next-line @typescript-eslint/no-require-imports
  const vue = require('vue')
  const makeSlotStub = () => vue.defineComponent({
    name: 'SlotStub',
    setup(_: unknown, { slots }: { slots: Record<string, () => unknown> }) {
      return () => vue.h('div', slots.default ? slots.default() : [])
    },
  })
  const makePopoverStub = () => vue.defineComponent({
    name: 'PopoverStub',
    props: { open: { type: Boolean, default: false } },
    emits: ['update:open'],
    setup(_: unknown, { slots }: { slots: Record<string, () => unknown> }) {
      return () => vue.h('div', slots.default ? slots.default() : [])
    },
  })
  const makeCommandItemStub = () => vue.defineComponent({
    name: 'CommandItemStub',
    props: { value: { type: String, default: '' }, disabled: { type: Boolean, default: false } },
    emits: ['select'],
    setup(props: { value: string; disabled: boolean }, { slots, emit }: { slots: Record<string, () => unknown>, emit: (e: string) => void }) {
      return () => vue.h(
        'div',
        { 'data-value': props.value, 'data-disabled': props.disabled || undefined, onClick: () => emit('select') },
        slots.default ? slots.default() : [],
      )
    },
  })
  const makeButtonStub = () => vue.defineComponent({
    name: 'ButtonStub',
    props: { disabled: { type: Boolean, default: false }, title: { type: String, default: '' }, type: { type: String, default: 'button' } },
    emits: ['click'],
    setup(props: { disabled: boolean; title: string; type: string }, { slots, emit }: { slots: Record<string, () => unknown>, emit: (e: string, ...a: unknown[]) => void }) {
      return () => vue.h(
        'button',
        { type: props.type, title: props.title, disabled: props.disabled || undefined, onClick: (e: Event) => emit('click', e) },
        slots.default ? slots.default() : [],
      )
    },
  })
  return { makeSlotStub, makePopoverStub, makeCommandItemStub, makeButtonStub }
})

vi.mock('@/components/ui/popover', () => ({
  Popover: makePopoverStub(),
  PopoverContent: makeSlotStub(),
  PopoverTrigger: makeSlotStub(),
}))
vi.mock('@/components/ui/command', () => ({
  Command: makeSlotStub(),
  CommandEmpty: makeSlotStub(),
  CommandGroup: makeSlotStub(),
  CommandInput: makeSlotStub(),
  CommandItem: makeCommandItemStub(),
  CommandList: makeSlotStub(),
  CommandSeparator: makeSlotStub(),
}))
vi.mock('@/components/ui/sidebar', () => ({
  SidebarMenu: makeSlotStub(),
  SidebarMenuItem: makeSlotStub(),
  SidebarMenuButton: makeSlotStub(),
  useSidebar: () => ({ isMobile: { value: false } }),
}))
vi.mock('@/components/ui/button', () => ({ Button: makeButtonStub() }))
vi.mock('vue-router', () => ({
  useRoute: () => ({ path: '/c/c1/pods', query: {} }),
  useRouter: () => ({ push: vi.fn() }),
}))

const platform = vi.hoisted(() => ({ desktop: true }))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => platform.desktop, isMac: () => false }))
vi.mock('@/composables/useUserScopedKey', async () => {
  const { computed } = await import('vue')
  return { useUserScopedKey: (base: string) => computed(() => base) }
})
const client = vi.hoisted(() => ({
  setNamespaceScope: null as unknown as ReturnType<typeof vi.fn>,
  getNamespaceScope: null as unknown as ReturnType<typeof vi.fn>,
}))
vi.mock('@/services/scoutClient', async () => {
  const { vi: v } = await import('vitest')
  client.setNamespaceScope = v.fn()
  client.getNamespaceScope = v.fn()
  return { createScoutClient: () => client }
})

const ctx = await vi.hoisted(async () => {
  const { ref } = await import('vue')
  return {
    cluster: ref<string | null>('c1'),
    namespace: ref<string | null>(null),
    namespaceLabel: ref('All namespaces'),
    namespaces: ref<string[]>([]),
    namespacesLoaded: ref(true),
    namespacesError: ref<string | null>(null),
    namespacesLimited: ref(false),
  }
})
vi.mock('@/stores/contextStore', () => ({
  useContextStore: () => ({ ...ctx, reconnectNamespaces: vi.fn(), setNamespace: vi.fn() }),
}))
vi.mock('@/stores/discoveryStore', async () => {
  const { ref } = await import('vue')
  return {
    useDiscoveryStore: () => ({ isReady: ref(true), currentClusterId: ref('c1'), isNamespaced: () => true }),
  }
})
vi.mock('@/composables/useRouteContext', async () => {
  const { ref } = await import('vue')
  return { useRouteContext: () => ({ resourceType: ref('pods') }) }
})
const hubAdmin = await vi.hoisted(async () => {
  const { ref } = await import('vue')
  return ref(false)
})
vi.mock('@/composables/useHubAdmin', () => ({
  useHubAdmin: () => hubAdmin,
}))
vi.mock('@/components/ScopeLimitHint.vue', () => ({ default: { template: '<span data-testid="scope-limit-hint" />' } }))

import NamespaceSelector from '@/components/layout/NamespaceSelector.vue'
import { useClusterCacheStore } from '@/stores/clusterCache'

const KEY = 'vorp:namespace-scope'

function scope(
  limited: boolean,
  entries: Array<[string, NamespaceScope['namespaces'][number]['state'], { ctx?: boolean; hint?: boolean }?]>,
  extra: Partial<Pick<NamespaceScope, 'unlistedNoAccess' | 'problem' | 'truncated'>> = {},
): NamespaceScope {
  return {
    limited, contextNamespace: 'team-a', truncated: false, unlistedNoAccess: false, problem: '', ...extra,
    namespaces: entries.map(([name, state, f]) => ({ name, state, fromContext: f?.ctx ?? false, hinted: f?.hint ?? false })),
  }
}

const mounted: VueWrapper[] = []

async function mountSelector(): Promise<VueWrapper> {
  const wrapper = mount(NamespaceSelector)
  mounted.push(wrapper)
  await flushPromises()
  return wrapper
}

// The context refs are shared: a selector left mounted would keep reacting.
afterEach(() => {
  for (const wrapper of mounted.splice(0)) wrapper.unmount()
})

async function openPopover(wrapper: VueWrapper): Promise<void> {
  wrapper.findComponent({ name: 'PopoverStub' }).vm.$emit('update:open', true)
  await flushPromises()
}

beforeEach(() => {
  localStorage.clear()
  platform.desktop = true
  setActivePinia(createPinia())
  ctx.namespaces.value = []
  ctx.namespacesLimited.value = false
  ctx.namespace.value = null
  client.setNamespaceScope.mockReset()
  client.getNamespaceScope.mockReset()
  client.getNamespaceScope.mockResolvedValue(scope(false, []))
  client.setNamespaceScope.mockImplementation((_c: string, names: string[]) =>
    Promise.resolve(scope(true, [['team-a', 'ACCESSIBLE', { ctx: true }], ...names.map(n => [n, 'ACCESSIBLE', { hint: true }] as [string, 'ACCESSIBLE', { hint: boolean }])])))
})

describe('NamespaceSelector — limited namespace scope', () => {
  it('a user who may list namespaces sees the plain selector and no editor', async () => {
    ctx.namespaces.value = ['default', 'team-a']
    const wrapper = await mountSelector()
    expect(wrapper.text()).toContain('All namespaces')
    expect(wrapper.find('[data-testid="namespace-scope-editor"]').exists()).toBe(false)
    expect(wrapper.find('button[title="Refresh access"]').exists()).toBe(false)
  })

  it('limited: "All accessible namespaces", the editor, and the scope read on open', async () => {
    ctx.namespacesLimited.value = true
    ctx.namespaces.value = ['team-a']
    client.getNamespaceScope.mockResolvedValue(scope(true, [['team-a', 'ACCESSIBLE', { ctx: true }]]))
    const wrapper = await mountSelector()
    expect(wrapper.text()).toContain('All accessible namespaces')
    expect(wrapper.text()).toContain('1 accessible')
    expect(wrapper.find('[data-testid="namespace-scope-editor"]').exists()).toBe(true)

    await openPopover(wrapper)
    expect(client.getNamespaceScope).toHaveBeenCalledWith('c1', false)
    expect(wrapper.text()).toContain('kubeconfig')
  })

  it('adding a namespace validates the name, registers it and shows a chip', async () => {
    ctx.namespacesLimited.value = true
    const wrapper = await mountSelector()
    const input = wrapper.find('input[aria-label="Add namespace"]')

    await input.setValue('Bad_Name')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(wrapper.text()).toMatch(/lowercase letters/)
    expect(client.setNamespaceScope).not.toHaveBeenCalled()

    await input.setValue('team-b')
    await wrapper.find('form').trigger('submit')
    await flushPromises()
    expect(client.setNamespaceScope).toHaveBeenCalledWith('c1', ['team-b'])
    expect(JSON.parse(localStorage.getItem(KEY)!)).toEqual({ c1: ['team-b'] })
    expect(wrapper.find('button[aria-label="Remove team-b"]').exists()).toBe(true)
    expect((input.element as HTMLInputElement).value).toBe('')
  })

  it('an added namespace the user cannot work in is listed apart with the reason, and can be removed', async () => {
    ctx.namespacesLimited.value = true
    ctx.namespaces.value = ['team-a']
    localStorage.setItem(KEY, JSON.stringify({ c1: ['team-c'] }))
    client.getNamespaceScope.mockResolvedValue(scope(true, [
      ['team-a', 'ACCESSIBLE', { ctx: true }], ['team-c', 'NO_ACCESS', { hint: true }],
    ]))
    const wrapper = await mountSelector()
    await openPopover(wrapper)

    const unavailable = wrapper.find('[data-value="na-team-c"]')
    expect(unavailable.exists()).toBe(true)
    expect(unavailable.attributes('data-disabled')).toBeDefined()
    expect(unavailable.text()).toContain('no access')

    await wrapper.find('button[aria-label="Remove team-c"]').trigger('click')
    await flushPromises()
    expect(client.setNamespaceScope).toHaveBeenLastCalledWith('c1', [])
  })

  it('"Refresh access" asks Scout to re-evaluate now', async () => {
    ctx.namespacesLimited.value = true
    const wrapper = await mountSelector()
    await wrapper.find('button[title="Refresh access"]').trigger('click')
    await flushPromises()
    expect(client.getNamespaceScope).toHaveBeenCalledWith('c1', true)
  })

  it('R18: a namespace list change re-reads the scope once, after it settles', async () => {
    ctx.namespacesLimited.value = true
    ctx.namespaces.value = ['team-a']
    const wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(client.getNamespaceScope).toHaveBeenCalledTimes(1)

    vi.useFakeTimers()
    try {
      ctx.namespaces.value = ['team-a', 'team-b']
      await flushPromises()
      await vi.advanceTimersByTimeAsync(500)
      ctx.namespaces.value = ['team-a', 'team-b', 'team-c']
      await flushPromises()
      await vi.advanceTimersByTimeAsync(999)
      expect(client.getNamespaceScope).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(1)
      expect(client.getNamespaceScope).toHaveBeenCalledTimes(2)
    } finally {
      vi.useRealTimers()
    }
  })

  it('F6: a recomputed list with the same names does not re-read the scope', async () => {
    ctx.namespacesLimited.value = true
    ctx.namespaces.value = ['team-a']
    const wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(client.getNamespaceScope).toHaveBeenCalledTimes(1)

    vi.useFakeTimers()
    try {
      ctx.namespaces.value = ['team-a'] // a new array, as every cache change makes
      await flushPromises()
      await vi.advanceTimersByTimeAsync(2_000)
      expect(client.getNamespaceScope).toHaveBeenCalledTimes(1)
    } finally {
      vi.useRealTimers()
    }
  })

  it('F3: a user with full rights opening the selector costs no scope evaluation', async () => {
    ctx.namespaces.value = ['default', 'team-a']
    const wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(client.getNamespaceScope).not.toHaveBeenCalled()
    expect(client.setNamespaceScope).not.toHaveBeenCalled()
  })

  it('R10: a user who may list namespaces but read a kind only in some sees the full list with unreadable ones marked', async () => {
    ctx.namespaces.value = ['team-a', 'team-x']
    // A table of the cluster is served from the readable namespaces.
    const cache = useClusterCacheStore()
    cache.getResourceSlot('c1', 'core/v1/pods/ns:*').scope = { kind: 'NAMESPACES', namespaces: ['team-a'], truncated: false }
    cache.bumpCacheVersion()
    client.getNamespaceScope.mockResolvedValue(scope(false, [
      ['team-a', 'ACCESSIBLE', { ctx: true }], ['team-x', 'NO_ACCESS'],
    ]))
    const wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(client.getNamespaceScope).toHaveBeenCalledWith('c1', false)
    expect(wrapper.find('[data-value="team-x"] [aria-label="No access"]').exists()).toBe(true)
    expect(wrapper.find('[data-value="team-a"] [aria-label="No access"]').exists()).toBe(false)
    // The list is the cluster's, not the scope's: plain labels, no editor.
    expect(wrapper.text()).toContain('All namespaces')
    expect(wrapper.text()).not.toContain('accessible')
    expect(wrapper.find('[data-testid="namespace-scope-editor"]').exists()).toBe(false)
    expect(wrapper.find('button[title="Refresh access"]').exists()).toBe(true)
  })
})

describe('NamespaceSelector — Server', () => {
  it('limited: accessible labels and "Refresh access", but no "Add namespace" (Scout finds them)', async () => {
    platform.desktop = false
    ctx.namespacesLimited.value = true
    ctx.namespaces.value = ['team-a', 'team-b']
    client.getNamespaceScope.mockResolvedValue(scope(true, [['team-a', 'ACCESSIBLE'], ['team-b', 'ACCESSIBLE']]))
    const wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(wrapper.text()).toContain('All accessible namespaces')
    expect(wrapper.find('[data-testid="namespace-scope-editor"]').exists()).toBe(false)
    expect(wrapper.find('button[title="Refresh access"]').exists()).toBe(true)
    expect(client.setNamespaceScope).not.toHaveBeenCalled()
  })

  it('R1: namespaces missing from the scope are marked only when Scout says unlisted ones are unreadable', async () => {
    platform.desktop = false
    ctx.namespaces.value = ['team-a', 'team-x']
    const cache = useClusterCacheStore()
    cache.getResourceSlot('c1', 'core/v1/secrets/ns:*').scope = { kind: 'NAMESPACES', namespaces: ['team-a'], truncated: false }
    cache.bumpCacheVersion()

    client.getNamespaceScope.mockResolvedValue(scope(false, [['team-a', 'ACCESSIBLE']], { unlistedNoAccess: true }))
    let wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(wrapper.find('[data-value="team-x"] [aria-label="No access"]').exists()).toBe(true)
    expect(wrapper.find('[data-value="team-a"] [aria-label="No access"]').exists()).toBe(false)
    wrapper.unmount()

    // A group with cluster-wide view: nothing is marked (review 1, R1).
    setActivePinia(createPinia())
    const fresh = useClusterCacheStore()
    fresh.getResourceSlot('c1', 'core/v1/secrets/ns:*').scope = { kind: 'NAMESPACES', namespaces: [], truncated: false }
    fresh.bumpCacheVersion()
    client.getNamespaceScope.mockResolvedValue(scope(false, [], { unlistedNoAccess: false }))
    wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(wrapper.find('[aria-label="No access"]').exists()).toBe(false)
  })

  it('no lock is shown once the scope no longer applies',async () => {
    platform.desktop = false
    ctx.namespaces.value = ['team-a', 'team-x']
    // A scope read earlier with unlistedNoAccess, but no table is served from
    // namespaces any more and the list is the cluster's: nothing is marked.
    const store = (await import('@/stores/namespaceScopeStore')).useNamespaceScopeStore()
    store.scopes = { c1: scope(false, [['team-a', 'ACCESSIBLE']], { unlistedNoAccess: true }) }
    const wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(wrapper.find('[aria-label="No access"]').exists()).toBe(false)
  })

  it('Scout\'s problem is shown under the list', async () => {
    platform.desktop = false
    ctx.namespacesLimited.value = true
    client.getNamespaceScope.mockResolvedValue(scope(true, [], { problem: 'Scout cannot read RoleBindings in this cluster' }))
    const wrapper = await mountSelector()
    await openPopover(wrapper)
    expect(wrapper.find('[data-testid="namespace-scope-status"]').text()).toContain('Scout cannot read RoleBindings')
  })

  it('more candidates than the hub checks: everybody is told, only an admin the limit', async () => {
    platform.desktop = false
    ctx.namespacesLimited.value = true
    client.getNamespaceScope.mockResolvedValue(scope(true, [['team-a', 'ACCESSIBLE']], { truncated: true }))

    hubAdmin.value = false
    let wrapper = await mountSelector()
    await openPopover(wrapper)
    const userRow = wrapper.find('[data-testid="namespace-scope-candidates-limit"]')
    expect(userRow.text()).toContain('Some namespaces you can read may be missing. Ask your VorPilot admin.')
    expect(userRow.text()).not.toContain('SCOUT_ACCESS_SCOPE_MAX_CANDIDATES')
    wrapper.unmount()

    hubAdmin.value = true
    wrapper = await mountSelector()
    await openPopover(wrapper)
    const row = wrapper.find('[data-testid="namespace-scope-candidates-limit"]')
    expect(row.text()).toContain('More namespaces than SCOUT_ACCESS_SCOPE_MAX_CANDIDATES')
    expect(row.text()).not.toContain('—') // the core alone names no settings page
    expect(row.find('[data-testid="scope-limit-hint"]').exists()).toBe(true)
    hubAdmin.value = false
  })

  describe('with an extension naming the settings page', () => {
    useExtension({ hubSettingsLink: { to: '/ext/settings', label: 'Ext settings' } })

    it("an admin's line names it", async () => {
      platform.desktop = false
      ctx.namespacesLimited.value = true
      client.getNamespaceScope.mockResolvedValue(scope(true, [['team-a', 'ACCESSIBLE']], { truncated: true }))
      hubAdmin.value = true
      const wrapper = await mountSelector()
      await openPopover(wrapper)
      expect(wrapper.find('[data-testid="namespace-scope-candidates-limit"]').text())
        .toContain('More namespaces than SCOUT_ACCESS_SCOPE_MAX_CANDIDATES — Ext settings')
      hubAdmin.value = false
    })
  })

  it('Desktop: the same line, without an admin to ask', async () => {
    platform.desktop = true
    ctx.namespacesLimited.value = true
    client.getNamespaceScope.mockResolvedValue(scope(true, [['team-a', 'ACCESSIBLE', { ctx: true }]], { truncated: true }))
    const wrapper = await mountSelector()
    await openPopover(wrapper)
    const row = wrapper.find('[data-testid="namespace-scope-candidates-limit"]')
    expect(row.text()).toContain('Some namespaces you can read may be missing.')
    expect(row.text()).not.toContain('admin')
  })
})
