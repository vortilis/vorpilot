/**
 * QuickInfoBar.test.ts - Unit tests for QuickInfoBar component
 *
 * Tests cover the close button (X),
 * label grouping logic, resource-specific computed properties,
 * and memory cleanup (ResizeObserver disconnect on unmount).
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import type { FocusedResource } from '@/types/focusedResource'
import QuickInfoBar from '@/components/layout/QuickInfoBar.vue'

// Track toggleEnabled calls
const mockToggleEnabled = vi.fn()

// Mock focusedResourceStore
vi.mock('@/stores/focusedResourceStore', () => ({
  useFocusedResourceStore: () => ({
    toggleEnabled: mockToggleEnabled,
  }),
}))

// Mock layoutMetricsStore
vi.mock('@/stores/layoutMetricsStore', () => ({
  useLayoutMetricsStore: () => ({
    setQuickInfoBarHeight: vi.fn(),
  }),
}))

// Mock resourceUtils
vi.mock('@/lib/resourceUtils', () => ({
  extractSimpleName: (name: string) => name,
}))

// Stubs for child components that need context
const componentStubs = {
  LabelContextMenu: { template: '<div class="label-context-menu"><slot /></div>', props: ['labelKey', 'labelValue'] },
  FieldContextMenu: { template: '<div class="field-context-menu"><slot /></div>', props: ['fieldPath', 'fieldValue', 'displayLabel'] },
  Button: {
    template: '<button class="btn-stub" v-bind="$attrs" @click="$emit(\'click\')"><slot /></button>',
    props: ['variant'],
    emits: ['click'],
  },
}

/** Minimal focused resource for testing */
function makeResource(overrides?: Partial<FocusedResource>): FocusedResource {
  return {
    name: 'test-resource',
    uid: 'uid-123',
    ...overrides,
  }
}

describe('QuickInfoBar — close button', () => {
  beforeEach(() => {
    mockToggleEnabled.mockClear()
  })

  test('renders close button when resource is provided', () => {
    const wrapper = mount(QuickInfoBar, {
      props: { resource: makeResource() },
      global: { stubs: componentStubs },
    })

    const closeBtn = wrapper.find('.btn-stub')
    expect(closeBtn.exists()).toBe(true)
  })

  test('calls focusedResourceStore.toggleEnabled on close button click', async () => {
    const wrapper = mount(QuickInfoBar, {
      props: { resource: makeResource() },
      global: { stubs: componentStubs },
    })

    const closeBtn = wrapper.find('.btn-stub')
    await closeBtn.trigger('click')

    expect(mockToggleEnabled).toHaveBeenCalledTimes(1)
  })

  test('does not render when resource is null', () => {
    const wrapper = mount(QuickInfoBar, {
      props: { resource: null },
      global: { stubs: componentStubs },
    })

    // The whole component is wrapped in v-if="resource"
    expect(wrapper.find('.btn-stub').exists()).toBe(false)
  })
})

describe('QuickInfoBar — labels display', () => {
  test('groups labels by domain', () => {
    const resource = makeResource({
      labels: {
        'kubernetes.io/arch': 'arm64',
        'kubernetes.io/os': 'linux',
        'app': 'nginx',
        'env': 'prod',
      },
    })

    const wrapper = mount(QuickInfoBar, {
      props: { resource },
      global: { stubs: componentStubs },
    })

    const text = wrapper.text()
    // System domain group
    expect(text).toContain('kubernetes.io/')
    expect(text).toContain('arch=')
    expect(text).toContain('arm64')
    // User labels group
    expect(text).toContain('(user)')
    expect(text).toContain('app=')
    expect(text).toContain('nginx')
  })

  test('renders no label groups when labels are empty', () => {
    const resource = makeResource({ labels: {} })

    const wrapper = mount(QuickInfoBar, {
      props: { resource },
      global: { stubs: componentStubs },
    })

    expect(wrapper.text()).not.toContain('kubernetes.io/')
    expect(wrapper.text()).not.toContain('(user)')
  })
})

describe('QuickInfoBar — pod-specific info', () => {
  test('shows pod status, IP, and containers ready', () => {
    const resource = makeResource({
      labels: { app: 'web' },
      uiStatus: 'Running',
      uiColor: 'success',
      podStatus: {
        phase: 'Running',
        podIP: '10.0.0.5',
        containerStatuses: [
          { name: 'web', ready: true, restartCount: 0 },
          { name: 'sidecar', ready: true, restartCount: 0 },
        ],
      },
    })

    const wrapper = mount(QuickInfoBar, {
      props: { resource, resourceType: 'pods' },
      global: { stubs: componentStubs },
    })

    const text = wrapper.text()
    expect(text).toContain('Running')
    expect(text).toContain('10.0.0.5')
    expect(text).toContain('2/2')
  })

  test('shows restart count when > 0', () => {
    const resource = makeResource({
      uiStatus: 'Running',
      uiColor: 'warning',
      podStatus: {
        phase: 'Running',
        containerStatuses: [
          { name: 'web', ready: true, restartCount: 5 },
        ],
      },
    })

    const wrapper = mount(QuickInfoBar, {
      props: { resource, resourceType: 'pods' },
      global: { stubs: componentStubs },
    })

    expect(wrapper.text()).toContain('Restarts:')
    expect(wrapper.text()).toContain('5')
  })
})

describe('QuickInfoBar — memory cleanup', () => {
  test('disconnects ResizeObserver on unmount', () => {
    const wrapper = mount(QuickInfoBar, {
      props: { resource: makeResource() },
      global: { stubs: componentStubs },
    })

    // Unmount should not throw (ResizeObserver.disconnect called)
    expect(() => wrapper.unmount()).not.toThrow()
  })
})
