/**
 * SearchSelect.test.ts — the app-styled select: the button shows the option's
 * label, the popover lists the options and picks one, and with allowTyped the
 * search text itself can be taken ("Use “…”") when no option matches, and
 * stays offered as it is typed letter by letter.
 */
import { describe, it, expect, afterEach } from 'vitest'
import { mount, flushPromises, type VueWrapper } from '@vue/test-utils'
import SearchSelect from '../SearchSelect.vue'

let wrapper: VueWrapper | null = null
afterEach(() => {
  wrapper?.unmount()
  wrapper = null
  document.body.innerHTML = ''
})

async function openSelect(props: { modelValue?: string; options: { value: string; label?: string }[]; allowTyped?: boolean }) {
  wrapper = mount(SearchSelect, { props: { modelValue: '', ...props }, attachTo: document.body })
  await wrapper.get('button').trigger('click')
  await flushPromises()
  return wrapper
}

const items = () => Array.from(document.body.querySelectorAll<HTMLElement>('[role="option"]'))

describe('SearchSelect', () => {
  it('shows the label of the value and picks an option from the list', async () => {
    const w = await openSelect({ modelValue: 'a', options: [{ value: 'a', label: 'Alpha' }, { value: 'b', label: 'Beta' }] })
    expect(w.get('button').text()).toContain('Alpha')
    expect(items().map(i => i.textContent?.trim())).toEqual(['Alpha', 'Beta'])
    items()[1].click()
    await flushPromises()
    expect(w.emitted('update:modelValue')?.[0]).toEqual(['b'])
    expect(w.emitted('update:open')?.at(-1)).toEqual([false])
  })

  it('takes the typed text when allowed and no option matches', async () => {
    const w = await openSelect({ options: [{ value: 'web' }], allowTyped: true })
    const input = document.body.querySelector('input') as HTMLInputElement
    input.value = 'jobs'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    const typed = document.body.querySelector('[data-testid="search-select-typed"]') as HTMLElement
    expect(typed.textContent).toContain('Use “jobs”')
    typed.click()
    await flushPromises()
    expect(w.emitted('update:modelValue')?.[0]).toEqual(['jobs'])
  })

  it('shows options that come after the search was typed (a list read meanwhile)', async () => {
    const w = await openSelect({ options: [], allowTyped: true, emptyText: 'None here.' } as never)
    const input = document.body.querySelector('input') as HTMLInputElement
    input.value = 'view'
    input.dispatchEvent(new Event('input'))
    await flushPromises()
    await w.setProps({ options: [{ value: 'view' }, { value: 'edit' }] })
    await flushPromises()
    const shown = items().filter(item => !item.closest('[hidden]') && item.dataset.testid !== 'search-select-typed')
    expect(shown.map(item => item.textContent?.trim())).toEqual(['view'])
    expect(document.body.textContent).not.toContain('None here.')
  })

  it('keeps offering the typed text as it is typed letter by letter, with no "nothing found" under it', async () => {
    await openSelect({ options: [{ value: 'web' }], allowTyped: true, emptyText: 'Nothing found.' } as never)
    const input = document.body.querySelector('input') as HTMLInputElement
    for (const text of ['z', 'zz', 'zz-new']) {
      input.value = text
      input.dispatchEvent(new Event('input'))
      await flushPromises()
    }
    const typed = document.body.querySelector('[data-testid="search-select-typed"]') as HTMLElement
    expect(typed.textContent).toContain('Use “zz-new”')
    // A hidden group would hide it in a browser (jsdom ignores the attribute).
    expect(typed.closest('[hidden]')).toBeNull()
    expect(document.body.textContent).not.toContain('Nothing found.')
  })
})
