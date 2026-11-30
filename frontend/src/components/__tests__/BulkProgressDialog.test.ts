// BulkProgressDialog.test.ts — the bulk progress dialog on a long list: its
// status line counts what is processed and failed and, once the pace is known,
// the time left; same-named rows of two namespaces are both shown with their
// namespace; Cancel — and closing while it runs — only asks the parent to stop
// the operation, a click outside is ignored; the list follows the running row;
// a cancelled run says what it left.
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { ref } from 'vue'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import BulkProgressDialog, { type ItemProgress } from '../BulkProgressDialog.vue'

vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({
  useDialogKeyboard: () => ({ dialogRef: ref(null) }),
}))

const passthrough = { template: '<div><slot /></div>' }
const button = {
  props: ['disabled'],
  emits: ['click'],
  template: '<button :disabled="disabled" @click="$emit(\'click\')"><slot /></button>',
}
const stubs = {
  Dialog: passthrough, DialogContent: passthrough, DialogDescription: passthrough,
  DialogFooter: passthrough, DialogHeader: passthrough, DialogTitle: passthrough,
  Button: button, KeyboardHint: passthrough,
}

function rows(n: number, status: (i: number) => ItemProgress['status']): ItemProgress[] {
  return Array.from({ length: n }, (_, i) => ({
    key: `deployments/ns/d-${i}`,
    name: `d-${i}`,
    namespace: 'ns',
    status: status(i),
  }))
}

describe('BulkProgressDialog', () => {
  beforeEach(() => setActivePinia(createPinia()))

  test('a long run shows processed, failed and the time left', () => {
    vi.useFakeTimers()
    try {
      vi.setSystemTime(100_000)
      // 300 of 1000 finished in 20 s: 700 more take about 47 s.
      const items = rows(1000, (i) => (i < 296 ? 'done' : i < 300 ? 'error' : i < 304 ? 'in_progress' : 'pending'))
      const wrapper = mount(BulkProgressDialog, {
        props: { open: true, title: 'Scaling 1000 resources', items, startedAt: 80_000 },
        global: { stubs },
      })
      expect(wrapper.text()).toContain('300 of 1000 processed · 4 failed · about 47 s left')
      expect(wrapper.findAll('.node-item')).toHaveLength(1000)
      wrapper.unmount()
    } finally {
      vi.useRealTimers()
    }
  })

  test('same-named rows of two namespaces are both shown, each with its namespace', () => {
    const items: ItemProgress[] = [
      { key: 'deployments/team-a/web', name: 'web', namespace: 'team-a', status: 'done' },
      { key: 'deployments/team-b/web', name: 'web', namespace: 'team-b', status: 'pending' },
    ]
    const wrapper = mount(BulkProgressDialog, { props: { open: true, title: 'Scaling', items }, global: { stubs } })
    const names = wrapper.findAll('.node-name').map((n) => n.text())
    expect(names).toEqual(['team-a/web', 'team-b/web'])
  })

  test('Cancel asks the parent to stop and keeps the dialog', async () => {
    const wrapper = mount(BulkProgressDialog, {
      props: { open: true, title: 'Scaling', items: rows(3, () => 'pending') },
      global: { stubs },
    })
    await wrapper.findAll('button').find((b) => b.text().includes('Cancel'))!.trigger('click')
    expect(wrapper.emitted('cancel')).toHaveLength(1)
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.emitted('update:open')).toBeUndefined()

    await wrapper.setProps({ cancelling: true })
    const cancelling = wrapper.findAll('button').find((b) => b.text().includes('Cancelling'))!
    expect(cancelling.attributes('disabled')).toBeDefined()
  })

  test('while it runs, closing is Cancel and a click outside is ignored; once done, closing closes', async () => {
    const Dialog = {
      props: ['open'],
      emits: ['update:open'],
      template: '<div><button class="x" @click="$emit(\'update:open\', false)" /><slot /></div>',
    }
    const DialogContent = {
      emits: ['interactOutside'],
      template: '<div><button class="outside" @click="$emit(\'interactOutside\', $event)" /><slot /></div>',
    }
    const wrapper = mount(BulkProgressDialog, {
      props: { open: true, title: 'Scaling', items: rows(2, () => 'in_progress') },
      global: { stubs: { ...stubs, Dialog, DialogContent } },
    })

    await wrapper.get('button.x').trigger('click')
    expect(wrapper.emitted('cancel')).toHaveLength(1)
    expect(wrapper.emitted('close')).toBeUndefined()
    expect(wrapper.emitted('update:open')).toBeUndefined()

    const click = new MouseEvent('click', { cancelable: true })
    wrapper.get('button.outside').element.dispatchEvent(click)
    expect(click.defaultPrevented).toBe(true)

    await wrapper.setProps({ items: rows(2, () => 'done') })
    await wrapper.get('button.x').trigger('click')
    expect(wrapper.emitted('close')).toHaveLength(1)
    expect(wrapper.emitted('update:open')).toEqual([[false]])
  })

  test('a long list follows the first row still running, until the user scrolls', async () => {
    const items = rows(50, (i) => (i < 30 ? 'done' : i === 30 ? 'in_progress' : 'pending'))
    const wrapper = mount(BulkProgressDialog, {
      props: { open: true, title: 'Scaling', items: rows(50, () => 'pending') },
      global: { stubs },
      attachTo: document.body,
    })
    const list = wrapper.get('.nodes-list').element as HTMLElement
    // jsdom lays nothing out: rows 20 px high, a list 100 px tall.
    Object.defineProperty(list, 'clientHeight', { configurable: true, value: 100 })
    for (const [i, row] of Array.from(list.children).entries()) {
      Object.defineProperty(row, 'offsetTop', { configurable: true, value: i * 20 })
      Object.defineProperty(row, 'offsetHeight', { configurable: true, value: 20 })
    }

    await wrapper.setProps({ items })
    await flushPromises()
    // Row 30 sits at 600 px: brought into view, a third down the list.
    expect(list.scrollTop).toBe(600 - 100 / 3)

    await wrapper.get('.nodes-list').trigger('wheel')
    list.scrollTop = 0
    await wrapper.setProps({ items: rows(50, (i) => (i < 40 ? 'done' : 'pending')) })
    await flushPromises()
    expect(list.scrollTop).toBe(0)
    wrapper.unmount()
  })

  test('a cancelled run says what was done and what it left', () => {
    const items = rows(4, (i) => (i < 2 ? 'done' : 'cancelled'))
    const wrapper = mount(BulkProgressDialog, { props: { open: true, title: 'Scaling', items }, global: { stubs } })
    expect(wrapper.text()).toContain('Scaling - Cancelled')
    expect(wrapper.text()).toContain('Cancelled: 2 done, 2 cancelled')
    expect(wrapper.findAll('button').some((b) => b.text().includes('Close'))).toBe(true)
  })
})
