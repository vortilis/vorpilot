/**
 * LabelsSection.test.ts — Unit tests for LabelsSection component logic
 *
 * Tests the sorting, visibility toggling, and copy formatting of labels.
 * Focuses on extracted functions that mirror LabelsSection.vue computed properties.
 */

import { describe, test, expect } from 'vitest'

// Extracted functions from LabelsSection.vue logic
const MAX_VISIBLE = 3

function computeAllEntries(labels?: Record<string, string>): Array<[string, string]> {
  return labels ? Object.entries(labels).sort(([a], [b]) => a.localeCompare(b)) : []
}

function computeHasLabels(labels?: Record<string, string>): boolean {
  return !!(labels && Object.keys(labels).length > 0)
}

function computeCanToggle(allEntries: Array<[string, string]>): boolean {
  return allEntries.length > MAX_VISIBLE
}

function computeVisibleEntries(
  allEntries: Array<[string, string]>,
  canToggle: boolean,
  expanded: boolean
): Array<[string, string]> {
  return canToggle && !expanded ? allEntries.slice(0, MAX_VISIBLE) : allEntries
}

function formatLabelCopy(key: string, value: string): string {
  return `${key}=${value}`
}

describe('LabelsSection — Sorting', () => {
  test('sorts labels alphabetically by key', () => {
    const labels = {
      'zebra': 'z-value',
      'apple': 'a-value',
      'mango': 'm-value',
    }
    const allEntries = computeAllEntries(labels)

    expect(allEntries).toHaveLength(3)
    expect(allEntries[0][0]).toBe('apple')
    expect(allEntries[1][0]).toBe('mango')
    expect(allEntries[2][0]).toBe('zebra')
  })

  test('sorts labels with numeric suffixes correctly', () => {
    const labels = {
      'label-10': 'val',
      'label-2': 'val',
      'label-1': 'val',
    }
    const allEntries = computeAllEntries(labels)

    // localeCompare sorts as strings: '1' < '10' < '2'
    expect(allEntries[0][0]).toBe('label-1')
    expect(allEntries[1][0]).toBe('label-10')
    expect(allEntries[2][0]).toBe('label-2')
  })

  test('handles labels with special characters in key names', () => {
    const labels = {
      'zone-us-east': 'val1',
      'app/name': 'val2',
      'app-name': 'val3',
    }
    const allEntries = computeAllEntries(labels)

    expect(allEntries[0][0]).toBe('app-name')
    expect(allEntries[1][0]).toBe('app/name')
    expect(allEntries[2][0]).toBe('zone-us-east')
  })

  test('sorts labels with mixed case', () => {
    const labels = {
      'Zebra': 'z',
      'apple': 'a',
      'Mango': 'm',
    }
    const allEntries = computeAllEntries(labels)

    // localeCompare sorts: 'apple' < 'Mango' < 'Zebra' (case-aware)
    expect(allEntries[0][0]).toBe('apple')
    expect(allEntries[1][0]).toBe('Mango')
    expect(allEntries[2][0]).toBe('Zebra')
  })

  test('preserves key/value pairs during sort', () => {
    const labels = {
      'z-key': 'z-value',
      'a-key': 'a-value',
    }
    const allEntries = computeAllEntries(labels)

    expect(allEntries[0]).toEqual(['a-key', 'a-value'])
    expect(allEntries[1]).toEqual(['z-key', 'z-value'])
  })
})

describe('LabelsSection — Visibility Toggle', () => {
  test('shows all labels when expanded is true', () => {
    const labels = {
      'label1': 'val1',
      'label2': 'val2',
      'label3': 'val3',
      'label4': 'val4',
    }
    const allEntries = computeAllEntries(labels)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, true)

    expect(visibleEntries).toHaveLength(4)
  })

  test('shows only first MAX_VISIBLE when collapsed and canToggle is true', () => {
    const labels = {
      'label1': 'val1',
      'label2': 'val2',
      'label3': 'val3',
      'label4': 'val4',
    }
    const allEntries = computeAllEntries(labels)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(true)
    expect(visibleEntries).toHaveLength(3)
  })

  test('canToggle is false when labels <= MAX_VISIBLE', () => {
    const labels = {
      'label1': 'val1',
      'label2': 'val2',
    }
    const allEntries = computeAllEntries(labels)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(false)
    expect(visibleEntries).toHaveLength(2)
  })

  test('shows all when canToggle is false even if expanded is false', () => {
    const labels = {
      'label1': 'val1',
      'label2': 'val2',
      'label3': 'val3',
    }
    const allEntries = computeAllEntries(labels)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(false)
    expect(visibleEntries).toHaveLength(3)
  })

  test('returns correct entries when toggling expanded', () => {
    const labels = {
      'a': 'val1',
      'b': 'val2',
      'c': 'val3',
      'd': 'val4',
    }
    const allEntries = computeAllEntries(labels)
    const canToggle = computeCanToggle(allEntries)

    const collapsedVisible = computeVisibleEntries(allEntries, canToggle, false)
    expect(collapsedVisible).toHaveLength(3)
    expect(collapsedVisible).toEqual(allEntries.slice(0, 3))

    const expandedVisible = computeVisibleEntries(allEntries, canToggle, true)
    expect(expandedVisible).toHaveLength(4)
    expect(expandedVisible).toEqual(allEntries)
  })

  test('boundary case: exactly MAX_VISIBLE labels', () => {
    const labels = {
      'a': 'val1',
      'b': 'val2',
      'c': 'val3',
    }
    const allEntries = computeAllEntries(labels)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(false)
    expect(visibleEntries).toHaveLength(3)
  })

  test('boundary case: MAX_VISIBLE + 1 labels', () => {
    const labels = {
      'a': 'val1',
      'b': 'val2',
      'c': 'val3',
      'd': 'val4',
    }
    const allEntries = computeAllEntries(labels)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(true)
    expect(visibleEntries).toHaveLength(3)
  })
})

describe('LabelsSection — Empty State', () => {
  test('hasLabels is false when labels is undefined', () => {
    expect(computeHasLabels(undefined)).toBe(false)
  })

  test('hasLabels is false when labels is empty object', () => {
    expect(computeHasLabels({})).toBe(false)
  })

  test('hasLabels is true when labels has entries', () => {
    expect(computeHasLabels({ 'key': 'value' })).toBe(true)
  })

  test('allEntries is empty array when labels is undefined', () => {
    expect(computeAllEntries(undefined)).toEqual([])
  })

  test('allEntries is empty array when labels is empty object', () => {
    expect(computeAllEntries({})).toEqual([])
  })
})

describe('LabelsSection — Copy Formatting', () => {
  test('formats label as key=value', () => {
    const result = formatLabelCopy('app', 'myapp')
    expect(result).toBe('app=myapp')
  })

  test('handles labels with special characters', () => {
    const result = formatLabelCopy('app.io/name', 'myapp')
    expect(result).toBe('app.io/name=myapp')
  })

  test('handles values with special characters', () => {
    const result = formatLabelCopy('env', 'prod-us-east-1')
    expect(result).toBe('env=prod-us-east-1')
  })

  test('handles values with spaces (kubectl selector format)', () => {
    const result = formatLabelCopy('key', 'value with spaces')
    expect(result).toBe('key=value with spaces')
  })

  test('handles empty values', () => {
    const result = formatLabelCopy('key', '')
    expect(result).toBe('key=')
  })

  test('preserves exact key and value', () => {
    const key = 'kubernetes.io/hostname'
    const value = 'node-1.example.com'
    const result = formatLabelCopy(key, value)
    expect(result).toBe(`${key}=${value}`)
  })
})
