/**
 * groupByApiGroup.test.ts - Unit tests for CRD grouping by API group
 *
 * Covers:
 * - Empty input returns empty array
 * - Groups items by API group field
 * - Sorts items within group alphabetically by label
 * - Sorts sub-groups alphabetically by groupName
 * - Maps empty group to 'core' key
 * - Single item per group
 * - Preserves all NavItem fields in output
 */
import { describe, test, expect } from 'vitest'
import { groupByApiGroup, type NavItem } from '../useNavigation'

// Helper to create minimal NavItem for testing
function makeItem(overrides: Partial<NavItem> = {}): NavItem {
  return {
    key: 'test.resource',
    name: 'resource',
    label: 'Resource',
    path: '/test.resource',
    namespaced: true,
    group: 'test.group',
    version: 'v1',
    ...overrides,
  }
}

describe('groupByApiGroup', () => {
  test('returns empty array for empty input', () => {
    expect(groupByApiGroup([])).toEqual([])
  })

  test('groups items by API group', () => {
    const items = [
      makeItem({ group: 'cert-manager.io', label: 'Certificates', name: 'certificates' }),
      makeItem({ group: 'cert-manager.io', label: 'Issuers', name: 'issuers' }),
      makeItem({ group: 'argoproj.io', label: 'Applications', name: 'applications' }),
    ]
    const result = groupByApiGroup(items)
    expect(result).toHaveLength(2)
    expect(result[0].groupName).toBe('argoproj.io') // alphabetical
    expect(result[0].items).toHaveLength(1)
    expect(result[1].groupName).toBe('cert-manager.io')
    expect(result[1].items).toHaveLength(2)
  })

  test('sorts items within group alphabetically by label', () => {
    const items = [
      makeItem({ group: 'test.io', label: 'Zebra', name: 'zebras' }),
      makeItem({ group: 'test.io', label: 'Alpha', name: 'alphas' }),
    ]
    const result = groupByApiGroup(items)
    expect(result[0].items[0].label).toBe('Alpha')
    expect(result[0].items[1].label).toBe('Zebra')
  })

  test('sorts sub-groups alphabetically by groupName', () => {
    const items = [
      makeItem({ group: 'z-group.io', name: 'zresource' }),
      makeItem({ group: 'a-group.io', name: 'aresource' }),
    ]
    const result = groupByApiGroup(items)
    expect(result[0].groupName).toBe('a-group.io')
    expect(result[1].groupName).toBe('z-group.io')
  })

  test('maps empty group to "core" key', () => {
    const items = [makeItem({ group: '', name: 'coreresource' })]
    const result = groupByApiGroup(items)
    expect(result[0].groupName).toBe('core')
  })

  test('handles single item per group', () => {
    const items = [makeItem({ group: 'solo.io', label: 'GatewayClasses', name: 'gatewayclasses' })]
    const result = groupByApiGroup(items)
    expect(result).toHaveLength(1)
    expect(result[0].items).toHaveLength(1)
  })

  test('preserves all NavItem fields in output', () => {
    const item = makeItem({
      key: 'cert-manager.io.certificates',
      name: 'certificates',
      label: 'Certificates',
      group: 'cert-manager.io',
      version: 'v1',
      namespaced: true,
      path: '/cert-manager.io.certificates',
    })
    const result = groupByApiGroup([item])
    expect(result[0].items[0]).toEqual(item)
  })
})
