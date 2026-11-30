/**
 * useSectionCopy.test.ts - Unit tests for useSectionCopy composable
 *
 * Coverage:
 * - Copy action with feedback
 * - Timer reset on subsequent copy
 * - Replace timer when copying different key
 * - Error handling (clipboard failure)
 * - Cleanup on unmount
 */
import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import { useSectionCopy } from '../useSectionCopy'
import * as clipboardUtils from '@/utils/clipboard'

// Mock clipboard utility
vi.mock('@/utils/clipboard', () => ({
  copyToClipboard: vi.fn()
}))

describe('useSectionCopy', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    vi.useFakeTimers()
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.useRealTimers()
  })

  test('should copy value and show feedback', async () => {
    const TestComponent = defineComponent({
      setup() {
        return useSectionCopy()
      },
      template: '<div></div>'
    })

    vi.mocked(clipboardUtils.copyToClipboard).mockResolvedValue(true)

    const wrapper = mount(TestComponent)
    const { copyValue, isCopied } = wrapper.vm as ReturnType<typeof useSectionCopy>

    expect(isCopied('test-key')).toBe(false)

    await copyValue('test-key', 'test value')

    expect(clipboardUtils.copyToClipboard).toHaveBeenCalledWith('test value')
    expect(isCopied('test-key')).toBe(true)

    wrapper.unmount()
  })

  test('should clear feedback after 2000ms', async () => {
    const TestComponent = defineComponent({
      setup() {
        return useSectionCopy()
      },
      template: '<div></div>'
    })

    vi.mocked(clipboardUtils.copyToClipboard).mockResolvedValue(true)

    const wrapper = mount(TestComponent)
    const { copyValue, isCopied } = wrapper.vm as ReturnType<typeof useSectionCopy>

    await copyValue('test-key', 'test value')
    expect(isCopied('test-key')).toBe(true)

    vi.advanceTimersByTime(2000)
    expect(isCopied('test-key')).toBe(false)

    wrapper.unmount()
  })

  test('should reset timer on subsequent copy', async () => {
    const TestComponent = defineComponent({
      setup() {
        return useSectionCopy()
      },
      template: '<div></div>'
    })

    vi.mocked(clipboardUtils.copyToClipboard).mockResolvedValue(true)

    const wrapper = mount(TestComponent)
    const { copyValue, isCopied } = wrapper.vm as ReturnType<typeof useSectionCopy>

    // First copy
    await copyValue('test-key', 'value 1')
    expect(isCopied('test-key')).toBe(true)

    // Advance 1000ms (halfway)
    vi.advanceTimersByTime(1000)
    expect(isCopied('test-key')).toBe(true)

    // Second copy (resets timer)
    await copyValue('test-key', 'value 2')
    expect(isCopied('test-key')).toBe(true)

    // Advance another 1000ms (1000ms since second copy)
    vi.advanceTimersByTime(1000)
    expect(isCopied('test-key')).toBe(true)

    // Advance final 1000ms (2000ms since second copy)
    vi.advanceTimersByTime(1000)
    expect(isCopied('test-key')).toBe(false)

    wrapper.unmount()
  })

  test('should replace timer when copying different key', async () => {
    const TestComponent = defineComponent({
      setup() {
        return useSectionCopy()
      },
      template: '<div></div>'
    })

    vi.mocked(clipboardUtils.copyToClipboard).mockResolvedValue(true)

    const wrapper = mount(TestComponent)
    const { copyValue, isCopied } = wrapper.vm as ReturnType<typeof useSectionCopy>

    // Copy first key
    await copyValue('key-1', 'value 1')
    expect(isCopied('key-1')).toBe(true)
    expect(isCopied('key-2')).toBe(false)

    // Copy second key (replaces timer)
    await copyValue('key-2', 'value 2')
    expect(isCopied('key-1')).toBe(false)
    expect(isCopied('key-2')).toBe(true)

    wrapper.unmount()
  })

  test('should handle clipboard failure gracefully', async () => {
    const TestComponent = defineComponent({
      setup() {
        return useSectionCopy()
      },
      template: '<div></div>'
    })

    vi.mocked(clipboardUtils.copyToClipboard).mockResolvedValue(false)

    const wrapper = mount(TestComponent)
    const { copyValue, isCopied } = wrapper.vm as ReturnType<typeof useSectionCopy>

    await copyValue('test-key', 'test value')

    // Should not show feedback if clipboard failed
    expect(isCopied('test-key')).toBe(false)

    wrapper.unmount()
  })

  test('should cleanup timer on unmount', async () => {
    const TestComponent = defineComponent({
      setup() {
        return useSectionCopy()
      },
      template: '<div></div>'
    })

    vi.mocked(clipboardUtils.copyToClipboard).mockResolvedValue(true)

    const wrapper = mount(TestComponent)
    const { copyValue, isCopied } = wrapper.vm as ReturnType<typeof useSectionCopy>

    await copyValue('test-key', 'test value')
    expect(isCopied('test-key')).toBe(true)

    // Unmount before timer fires
    wrapper.unmount()

    // Advance timer (should not throw or leak)
    vi.advanceTimersByTime(2000)

    // No assertions needed - just verify no errors
  })

  test('should handle multiple rapid copies', async () => {
    const TestComponent = defineComponent({
      setup() {
        return useSectionCopy()
      },
      template: '<div></div>'
    })

    vi.mocked(clipboardUtils.copyToClipboard).mockResolvedValue(true)

    const wrapper = mount(TestComponent)
    const { copyValue, isCopied } = wrapper.vm as ReturnType<typeof useSectionCopy>

    // Rapid copies
    await copyValue('key-1', 'value 1')
    await copyValue('key-2', 'value 2')
    await copyValue('key-3', 'value 3')

    // Only last key should be copied
    expect(isCopied('key-1')).toBe(false)
    expect(isCopied('key-2')).toBe(false)
    expect(isCopied('key-3')).toBe(true)

    wrapper.unmount()
  })
})
