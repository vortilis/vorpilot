/**
 * KeyboardHint.test.ts - Unit tests for KeyboardHint component
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import KeyboardHint from '../KeyboardHint.vue'

describe('KeyboardHint', () => {
  test('renders a kbd element', () => {
    const wrapper = mount(KeyboardHint, { slots: { default: 'Esc' } })
    expect(wrapper.element.tagName).toBe('KBD')
  })

  test('renders slot content', () => {
    const wrapper = mount(KeyboardHint, { slots: { default: 'Enter' } })
    expect(wrapper.text()).toBe('Enter')
  })

  test('applies base classes', () => {
    const wrapper = mount(KeyboardHint, { slots: { default: 'Esc' } })
    expect(wrapper.classes()).toContain('font-mono')
    expect(wrapper.classes()).toContain('ml-1.5')
  })

  test('merges additional class prop', () => {
    const wrapper = mount(KeyboardHint, {
      props: { class: 'text-red-500' },
      slots: { default: 'Esc' },
    })
    expect(wrapper.classes()).toContain('text-red-500')
  })
})
