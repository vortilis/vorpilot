/**
 * WhatsNewDialog.test.ts — the dialog after an update: notice first, icons and
 * links from the screen or action, the shortcut of an action, "also" with
 * versions; a link closes, opens its screen and leaves a notification that
 * reopens the same digest; All releases goes to Settings → About; closing
 * counts the version as told; Full changelog opens the releases page. The
 * releases are a fixture, not the shipped notes.
 */
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import WhatsNewDialog from '../WhatsNewDialog.vue'
import { FORMER_PENDING_KEY, LAST_SEEN_KEY, __resetWhatsNewForTests, useWhatsNew } from '@/features/whatsnew/useWhatsNew'
import { useNotificationStore } from '@/stores/notificationStore'

const push = vi.fn()
vi.mock('vue-router', () => ({ useRouter: () => ({ push }) }))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))
const openUrl = vi.hoisted(() => vi.fn())
vi.mock('../../../../wailsjs/runtime/runtime', () => ({ BrowserOpenURL: openUrl }))
vi.mock('@/features/whatsnew/releases', () => ({
  RELEASES: [
    {
      version: '0.15.0',
      items: [
        { title: 'Clusters page', text: 'All clusters.', screen: 'clusters' },
        { title: 'Affinity', text: 'Where pods run.', action: 'action.affinity' },
      ],
      also: ['a fix'],
    },
    {
      version: '0.14.2',
      items: [{ notice: true, title: 'Settings moved', text: 'Select the files again.', screen: 'settings' }],
      also: ['another fix'],
    },
  ],
}))

const passthrough = { template: '<div><slot /></div>' }
/** What reka hands to an open-auto-focus listener; the dialog must prevent it. */
const autoFocus = { preventDefault: vi.fn() }
const stubs = {
  // Esc, the overlay and the X all close through update:open(false).
  Dialog: {
    props: ['open'], emits: ['update:open'],
    template: '<div v-if="open"><button data-testid="dialog-close" @click="$emit(\'update:open\', false)" /><slot /></div>',
  },
  DialogContent: defineComponent({ emits: ['openAutoFocus'], mounted() { this.$emit('openAutoFocus', autoFocus) }, template: '<div><slot /></div>' }),
  DialogHeader: passthrough, DialogTitle: passthrough,
  DialogDescription: passthrough, DialogFooter: passthrough, KeyboardHint: { template: '<kbd><slot /></kbd>' },
  Button: { emits: ['click'], template: '<button @click="$emit(\'click\')"><slot /></button>' },
}

async function mountAfterUpdate() {
  const wrapper = mount(WhatsNewDialog, { global: { stubs } })
  localStorage.setItem(LAST_SEEN_KEY, '0.14.1')
  useWhatsNew().checkAtStart('0.15.0')
  await flushPromises()
  return wrapper
}

describe('WhatsNewDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    localStorage.clear()
    __resetWhatsNewForTests()
    vi.clearAllMocks()
  })
  afterEach(() => __resetWhatsNewForTests())

  test('shows the notice first, then the highlights, the shortcut and the "also" lines', async () => {
    const wrapper = await mountAfterUpdate()

    expect(wrapper.text()).toContain('Since your last update: 0.14.1 → 0.15.0')
    const rows = wrapper.findAll('li[data-testid^="whats-new-"]')
    expect(rows.map(r => r.attributes('data-testid'))).toEqual(['whats-new-notice', 'whats-new-item', 'whats-new-item'])
    expect(rows[0].text()).toContain('Settings moved')
    expect(rows[0].text()).toContain('Open Settings')
    expect(rows[2].find('kbd').text()).toMatch(/A$/)
    expect(wrapper.get('[data-testid="whats-new-also"]').text()).toContain('a fix')
    expect(wrapper.get('[data-testid="whats-new-also"]').text()).toContain('0.14.2')
  })

  test('a link closes, opens its screen, counts the version and offers the way back to the same digest', async () => {
    const wrapper = await mountAfterUpdate()
    await wrapper.findAll('[data-testid="whats-new-go"]')[1].trigger('click')
    await flushPromises()

    expect(push).toHaveBeenCalledWith('/clusters')
    expect(useWhatsNew().open.value).toBe(false)
    expect(localStorage.getItem(LAST_SEEN_KEY)).toBe('0.15.0')

    const note = useNotificationStore().notifications.at(-1)!
    expect(note.title).toBe(`Opened from What's new`)
    expect(note.action?.label).toBe(`Back to What's new`)
    note.action!.handler()
    await flushPromises()
    expect(useWhatsNew().open.value).toBe(true)
    expect(wrapper.text()).toContain('Since your last update: 0.14.1 → 0.15.0')
  })

  test('takes no focus on open, so Enter is Got it and not the first link', async () => {
    await mountAfterUpdate()
    expect(autoFocus.preventDefault).toHaveBeenCalled()
  })

  test('Full changelog opens the releases page and keeps the dialog', async () => {
    const wrapper = await mountAfterUpdate()
    await wrapper.get('[data-testid="whats-new-changelog"]').trigger('click')
    expect(openUrl).toHaveBeenCalledWith('https://github.com/vortilis/vorpilot/releases')
    expect(useWhatsNew().open.value).toBe(true)
  })

  test('All releases goes to Settings → About and counts the version', async () => {
    const wrapper = await mountAfterUpdate()
    await wrapper.get('[data-testid="whats-new-all"]').trigger('click')
    expect(push).toHaveBeenCalledWith({ path: '/settings', query: { section: 'whats-new' } })
    expect(useWhatsNew().open.value).toBe(false)
    expect(localStorage.getItem(LAST_SEEN_KEY)).toBe('0.15.0')
  })

  test.each([['Got it', 'whats-new-ok'], ['Esc, the overlay or the X', 'dialog-close']])('%s closes and counts the version', async (_, testid) => {
    const wrapper = await mountAfterUpdate()
    expect(localStorage.getItem(LAST_SEEN_KEY)).toBe('0.14.1')
    await wrapper.get(`[data-testid="${testid}"]`).trigger('click')
    expect(useWhatsNew().open.value).toBe(false)
    expect(localStorage.getItem(LAST_SEEN_KEY)).toBe('0.15.0')
  })

  test('no notification when the link leads nowhere new', async () => {
    push.mockResolvedValueOnce(new Error('duplicated'))
    const wrapper = await mountAfterUpdate()
    const before = useNotificationStore().notifications.length
    await wrapper.findAll('[data-testid="whats-new-go"]')[1].trigger('click')
    await flushPromises()
    expect(useNotificationStore().notifications).toHaveLength(before)
  })

  test('nothing to reopen before a digest was shown', () => {
    expect(useWhatsNew().reopen()).toBe(false)
  })

  test('the former updater\'s mark: this release told without a known previous version, the mark removed', async () => {
    const wrapper = mount(WhatsNewDialog, { global: { stubs } })
    localStorage.removeItem(LAST_SEEN_KEY)
    localStorage.setItem(FORMER_PENDING_KEY, JSON.stringify({ version: '0.15.0', notes: 'old text', stashedAt: 1 }))
    useWhatsNew().checkAtStart('0.15.0')
    await flushPromises()

    expect(wrapper.text()).toContain('In VorPilot 0.15.0')
    expect(wrapper.findAll('[data-testid="whats-new-item"]')).toHaveLength(2)
    expect(wrapper.find('[data-testid="whats-new-notice"]').exists()).toBe(false)
    expect(localStorage.getItem(FORMER_PENDING_KEY)).toBeNull()
  })

  test('the former mark is removed on any start', () => {
    localStorage.setItem(LAST_SEEN_KEY, '0.15.0')
    localStorage.setItem(FORMER_PENDING_KEY, 'not json')
    useWhatsNew().checkAtStart('0.15.0')
    expect(localStorage.getItem(FORMER_PENDING_KEY)).toBeNull()
  })

  test('first start shows nothing and remembers the version', () => {
    useWhatsNew().checkAtStart('0.15.0')
    expect(useWhatsNew().open.value).toBe(false)
    expect(localStorage.getItem(LAST_SEEN_KEY)).toBe('0.15.0')
  })
})
