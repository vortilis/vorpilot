/**
 * Command.highlight.test.ts — a Command opened with a modelValue highlights the
 * item of that value and scrolls it into view (reka ListboxRoot), so the
 * cluster and namespace selectors open on their current value instead of the
 * first item.
 */
import { describe, it, expect, vi, beforeAll } from 'vitest'
import { defineComponent, h, nextTick } from 'vue'
import { mount, flushPromises } from '@vue/test-utils'
import { Command, CommandGroup, CommandItem, CommandList } from '@/components/ui/command'

const scrollIntoView = vi.fn()
beforeAll(() => {
  // jsdom has no layout: ListboxRoot scrolls the highlighted item into view.
  Element.prototype.scrollIntoView = scrollIntoView
})

function list(modelValue?: string) {
  return defineComponent({
    setup: () => () => h(Command, modelValue === undefined ? {} : { modelValue }, () =>
      h(CommandList, () =>
        h(CommandGroup, () => ['alpha', 'beta', 'gamma'].map(value =>
          h(CommandItem, { key: value, value }, () => value),
        )),
      ),
    ),
  })
}

async function highlighted(modelValue?: string): Promise<string[]> {
  const wrapper = mount(list(modelValue), { attachTo: document.body })
  await nextTick()
  await flushPromises()
  const items = wrapper.findAll('[data-highlighted]').map(item => item.text())
  wrapper.unmount()
  return items
}

describe('Command highlight of the current value', () => {
  it('highlights and scrolls to the item matching modelValue', async () => {
    scrollIntoView.mockClear()
    expect(await highlighted('gamma')).toEqual(['gamma'])
    expect(scrollIntoView).toHaveBeenCalled()
  })

  it('falls back to the first item without a current value', async () => {
    expect(await highlighted()).toEqual(['alpha'])
    expect(await highlighted('missing')).toEqual(['alpha'])
  })
})
