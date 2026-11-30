/**
 * Unit tests for BackButton primitive.
 *
 * Behaviour-focused: render structure, accessibility-relevant text content,
 * and click emission. Visual styling (CSS) is not asserted — it lives in
 * scoped styles and is covered by manual smoke matrix in the consuming views.
 */
import { describe, it, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import { BackButton } from '../index'

describe('BackButton', () => {
  it('renders a button with visible "Back" text', () => {
    const wrapper = mount(BackButton)
    const button = wrapper.find('button.back-btn')
    expect(button.exists()).toBe(true)
    expect(button.text()).toContain('Back')
  })

  it('renders the ArrowLeft icon', () => {
    // Icon component renders as an <svg> from lucide-vue-next.
    const wrapper = mount(BackButton)
    expect(wrapper.find('svg').exists()).toBe(true)
  })

  it('renders the [Esc] keyboard hint badge', () => {
    const wrapper = mount(BackButton)
    const kbd = wrapper.find('kbd.kbd')
    expect(kbd.exists()).toBe(true)
    expect(kbd.text()).toBe('Esc')
  })

  it('emits "click" when the button is clicked', async () => {
    const wrapper = mount(BackButton)
    await wrapper.find('button.back-btn').trigger('click')
    expect(wrapper.emitted('click')).toBeTruthy()
    expect(wrapper.emitted('click')).toHaveLength(1)
  })

  it('does not require an aria-label — visible "Back" text is the accessible name', () => {
    // The legacy back-btn pattern relies on the visible "Back" text serving as the
    // accessible name (ARIA-supported: button content becomes the name). Asserting
    // the absence here guards against a regression that would cause double-announcement
    // on screen readers ("Back Back" or "Back, button").
    const wrapper = mount(BackButton)
    const button = wrapper.find('button.back-btn')
    expect(button.attributes('aria-label')).toBeUndefined()
  })
})
