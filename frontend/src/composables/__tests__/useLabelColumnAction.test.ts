/**
 * useLabelColumnAction tests
 *
 * Tests pure utility functions (extractHeaderFromKey, deduplicateHeader)
 * and the addLabelColumn composable action (with mocked notifications).
 */

import { describe, test, expect, beforeEach, vi } from 'vitest'
import { extractHeaderFromKey, deduplicateHeader, useLabelColumnAction } from '../useLabelColumnAction'
import { useLabelMappingsStore } from '@/stores/labelMappingsStore'

// Mock notifications (matches existing pattern from useYamlTemplates tests)
const mockSuccess = vi.fn()
const mockInfo = vi.fn()

vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({
    success: mockSuccess,
    error: vi.fn(),
    warning: vi.fn(),
    info: mockInfo,
  }),
}))

describe('extractHeaderFromKey', () => {
  test('extracts part after last slash', () => {
    expect(extractHeaderFromKey('topology.kubernetes.io/zone')).toBe('zone')
  })

  test('returns full key when no slash', () => {
    expect(extractHeaderFromKey('app')).toBe('app')
  })

  test('handles standard kubernetes.io labels', () => {
    expect(extractHeaderFromKey('app.kubernetes.io/name')).toBe('name')
  })

  test('handles custom domain labels', () => {
    expect(extractHeaderFromKey('custom/zone')).toBe('zone')
  })

  test('handles multiple slashes (takes last segment)', () => {
    expect(extractHeaderFromKey('a/b/c')).toBe('c')
  })
})

describe('deduplicateHeader', () => {
  test('returns header as-is when no conflict', () => {
    expect(deduplicateHeader('zone', [])).toBe('zone')
  })

  test('returns header as-is when no matching existing headers', () => {
    expect(deduplicateHeader('zone', ['app', 'env'])).toBe('zone')
  })

  test('appends -2 on single conflict', () => {
    expect(deduplicateHeader('zone', ['zone'])).toBe('zone-2')
  })

  test('appends -3 when -2 already taken', () => {
    expect(deduplicateHeader('zone', ['zone', 'zone-2'])).toBe('zone-3')
  })

  test('handles sequential conflicts', () => {
    expect(deduplicateHeader('zone', ['zone', 'zone-2', 'zone-3'])).toBe('zone-4')
  })
})

describe('useLabelColumnAction', () => {
  let store: ReturnType<typeof useLabelMappingsStore>

  beforeEach(() => {
    localStorage.clear()
    store = useLabelMappingsStore()
    mockSuccess.mockClear()
    mockInfo.mockClear()
  })

  test('adds mapping and shows success toast', () => {
    const { addLabelColumn } = useLabelColumnAction()

    addLabelColumn('pods', 'app')

    expect(store.getMappings('pods')).toEqual([
      { labelKey: 'app', header: 'app' },
    ])
    expect(mockSuccess).toHaveBeenCalledOnce()
    expect(mockSuccess).toHaveBeenCalledWith(
      "Column 'app' added",
      'Label column added for pods',
    )
  })

  test('shows info toast when mapping already exists', () => {
    store.addMapping('pods', { labelKey: 'app', header: 'app' })
    const { addLabelColumn } = useLabelColumnAction()

    addLabelColumn('pods', 'app')

    // Should not add duplicate
    expect(store.getMappings('pods')).toHaveLength(1)
    expect(mockInfo).toHaveBeenCalledOnce()
    expect(mockInfo).toHaveBeenCalledWith(
      "Column 'app' already exists",
      'Label app is already mapped for pods',
    )
    expect(mockSuccess).not.toHaveBeenCalled()
  })

  test('extracts header from label key with slash', () => {
    const { addLabelColumn } = useLabelColumnAction()

    addLabelColumn('pods', 'app.kubernetes.io/name')

    expect(store.getMappings('pods')).toEqual([
      { labelKey: 'app.kubernetes.io/name', header: 'name' },
    ])
  })

  test('deduplicates header when conflict exists', () => {
    store.addMapping('pods', { labelKey: 'topology.kubernetes.io/zone', header: 'zone' })
    const { addLabelColumn } = useLabelColumnAction()

    addLabelColumn('pods', 'custom/zone')

    const mappings = store.getMappings('pods')
    expect(mappings).toHaveLength(2)
    expect(mappings[1]).toEqual({ labelKey: 'custom/zone', header: 'zone-2' })
    expect(mockSuccess).toHaveBeenCalledWith(
      "Column 'zone-2' added",
      'Label column added for pods',
    )
  })

  test('works with dotted resource types (normalization)', () => {
    const { addLabelColumn } = useLabelColumnAction()

    addLabelColumn('apps.deployments', 'env')

    expect(store.getMappings('deployments')).toEqual([
      { labelKey: 'env', header: 'env' },
    ])
  })
})
