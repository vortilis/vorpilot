// HelmPicker.test.ts — the picker's trigger shows the current option's label
// (an empty value such as "All namespaces" included) under its accessible name;
// an option shows its hint.
import { describe, it, expect } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import HelmPicker from '../HelmPicker.vue'

const options = [
  { value: '', label: 'All namespaces' },
  { value: 'apps', label: 'apps' },
]

describe('HelmPicker', () => {
  it('labels the trigger with the current option and its accessible name', async () => {
    const wrapper = mount(HelmPicker, { props: { options, label: 'Namespace', modelValue: '' } })
    const trigger = wrapper.get('button')
    expect(trigger.text()).toContain('All namespaces')
    expect(trigger.attributes('aria-label')).toBe('Namespace')

    await wrapper.setProps({ modelValue: 'apps' })
    expect(wrapper.get('button').text()).toContain('apps')
  })

  it('shows an option\'s hint on its right', async () => {
    const wrapper = mount(HelmPicker, {
      attachTo: document.body,
      props: {
        options: [
          { value: 'apps', label: 'apps', hint: '12' },
          { value: 'chosen', label: 'chosen' },
        ],
        label: 'Namespace', modelValue: 'apps',
      },
    })
    await wrapper.get('button').trigger('keydown', { key: 'Enter' })
    await flushPromises()
    const items = Array.from(document.body.querySelectorAll('[role="menuitem"]'))
    expect(items.map(item => item.querySelector('span.truncate')?.textContent)).toEqual(['apps', 'chosen'])
    expect(items[0].querySelector('span.tabular-nums')?.textContent).toBe('12')
    expect(items[1].querySelector('span.tabular-nums')).toBeNull()
    wrapper.unmount()
  })
})
