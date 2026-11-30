/**
 * AnnotationsSection.test.ts — Unit tests for AnnotationsSection component logic
 *
 * Tests the sorting, visibility toggling, value truncation, and copy functionality.
 * Mirrors the computed properties and methods in AnnotationsSection.vue.
 */

import { describe, test, expect } from 'vitest'

// Extracted functions from AnnotationsSection.vue logic
const MAX_VISIBLE = 3
const MAX_LENGTH = 100

function computeAllEntries(annotations?: Record<string, string>): Array<[string, string]> {
  return annotations ? Object.entries(annotations).sort(([a], [b]) => a.localeCompare(b)) : []
}

function computeHasAnnotations(annotations?: Record<string, string>): boolean {
  return !!(annotations && Object.keys(annotations).length > 0)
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

function isTruncated(value: string): boolean {
  return value.length > MAX_LENGTH
}

function displayValue(value: string, isExpanded: boolean): string {
  if (isExpanded || value.length <= MAX_LENGTH) {
    return value
  }
  return `${value.slice(0, MAX_LENGTH)}...`
}

function formatAnnotationCopy(key: string, value: string): string {
  return `${key}=${value}`
}

describe('AnnotationsSection — Sorting', () => {
  test('sorts annotations alphabetically by key', () => {
    const annotations = {
      'zebra': 'z-value',
      'apple': 'a-value',
      'mango': 'm-value',
    }
    const allEntries = computeAllEntries(annotations)

    expect(allEntries).toHaveLength(3)
    expect(allEntries[0][0]).toBe('apple')
    expect(allEntries[1][0]).toBe('mango')
    expect(allEntries[2][0]).toBe('zebra')
  })

  test('handles annotations with slashes in key names', () => {
    const annotations = {
      'kubernetes.io/version': 'v1.28',
      'app.io/name': 'myapp',
      'custom/field': 'value',
    }
    const allEntries = computeAllEntries(annotations)

    expect(allEntries[0][0]).toBe('app.io/name')
    expect(allEntries[1][0]).toBe('custom/field')
    expect(allEntries[2][0]).toBe('kubernetes.io/version')
  })

  test('handles annotations with dots in key names', () => {
    const annotations = {
      'zone.alpha.kubernetes.io': 'us-east-1',
      'alpha.kubernetes.io/critical': 'true',
      'custom.key': 'value',
    }
    const allEntries = computeAllEntries(annotations)

    expect(allEntries[0][0]).toBe('alpha.kubernetes.io/critical')
    expect(allEntries[1][0]).toBe('custom.key')
    expect(allEntries[2][0]).toBe('zone.alpha.kubernetes.io')
  })

  test('preserves key/value pairs during sort', () => {
    const annotations = {
      'z-key': 'z-value',
      'a-key': 'a-value',
    }
    const allEntries = computeAllEntries(annotations)

    expect(allEntries[0]).toEqual(['a-key', 'a-value'])
    expect(allEntries[1]).toEqual(['z-key', 'z-value'])
  })
})

describe('AnnotationsSection — Visibility Toggle', () => {
  test('shows all annotations when expanded is true', () => {
    const annotations = {
      'ann1': 'val1',
      'ann2': 'val2',
      'ann3': 'val3',
      'ann4': 'val4',
    }
    const allEntries = computeAllEntries(annotations)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, true)

    expect(visibleEntries).toHaveLength(4)
  })

  test('shows only first MAX_VISIBLE when collapsed and canToggle is true', () => {
    const annotations = {
      'ann1': 'val1',
      'ann2': 'val2',
      'ann3': 'val3',
      'ann4': 'val4',
    }
    const allEntries = computeAllEntries(annotations)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(true)
    expect(visibleEntries).toHaveLength(3)
  })

  test('canToggle is false when annotations <= MAX_VISIBLE', () => {
    const annotations = {
      'ann1': 'val1',
      'ann2': 'val2',
    }
    const allEntries = computeAllEntries(annotations)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(false)
    expect(visibleEntries).toHaveLength(2)
  })

  test('toggling expanded state changes visibleEntries count', () => {
    const annotations = {
      'a': 'val1',
      'b': 'val2',
      'c': 'val3',
      'd': 'val4',
    }
    const allEntries = computeAllEntries(annotations)
    const canToggle = computeCanToggle(allEntries)

    const collapsedVisible = computeVisibleEntries(allEntries, canToggle, false)
    expect(collapsedVisible).toHaveLength(3)

    const expandedVisible = computeVisibleEntries(allEntries, canToggle, true)
    expect(expandedVisible).toHaveLength(4)
  })

  test('boundary case: exactly MAX_VISIBLE annotations', () => {
    const annotations = {
      'a': 'val1',
      'b': 'val2',
      'c': 'val3',
    }
    const allEntries = computeAllEntries(annotations)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(false)
    expect(visibleEntries).toHaveLength(3)
  })

  test('boundary case: MAX_VISIBLE + 1 annotations', () => {
    const annotations = {
      'a': 'val1',
      'b': 'val2',
      'c': 'val3',
      'd': 'val4',
    }
    const allEntries = computeAllEntries(annotations)
    const canToggle = computeCanToggle(allEntries)
    const visibleEntries = computeVisibleEntries(allEntries, canToggle, false)

    expect(canToggle).toBe(true)
    expect(visibleEntries).toHaveLength(3)
  })
})

describe('AnnotationsSection — Truncation', () => {
  test('isTruncated returns false for short values', () => {
    expect(isTruncated('short')).toBe(false)
    expect(isTruncated('a'.repeat(50))).toBe(false)
    expect(isTruncated('a'.repeat(100))).toBe(false)
  })

  test('isTruncated returns true for values > MAX_LENGTH', () => {
    expect(isTruncated('a'.repeat(101))).toBe(true)
    expect(isTruncated('a'.repeat(200))).toBe(true)
    expect(isTruncated('a'.repeat(1000))).toBe(true)
  })

  test('boundary: MAX_LENGTH characters exactly', () => {
    const value = 'a'.repeat(MAX_LENGTH)
    expect(isTruncated(value)).toBe(false)
  })

  test('boundary: MAX_LENGTH + 1 characters', () => {
    const value = 'a'.repeat(MAX_LENGTH + 1)
    expect(isTruncated(value)).toBe(true)
  })

  test('displayValue returns full value when not truncated', () => {
    const value = 'short value under 100 chars'
    expect(displayValue(value, false)).toBe(value)
  })

  test('displayValue returns full value when expanded, even if truncated', () => {
    const longValue = 'a'.repeat(150)
    expect(displayValue(longValue, true)).toBe(longValue)
    expect(displayValue(longValue, true)).not.toContain('...')
  })

  test('displayValue truncates to MAX_LENGTH with ellipsis when needed', () => {
    const longValue = 'a'.repeat(150)
    const result = displayValue(longValue, false)

    expect(result).toContain('...')
    expect(result.length).toBeLessThan(longValue.length)
    expect(result.slice(0, 100)).toBe('a'.repeat(100))
  })

  test('displayValue handles mixed content truncation', () => {
    const value = 'BEGIN' + 'x'.repeat(150) + 'END'
    const result = displayValue(value, false)

    expect(result).toBe('BEGIN' + 'x'.repeat(95) + '...')
    expect(result.endsWith('...')).toBe(true)
  })

  test('displayValue respects exact MAX_LENGTH boundary', () => {
    const value = 'a'.repeat(MAX_LENGTH)
    const result = displayValue(value, false)

    // Should not truncate if exactly at limit
    expect(result).not.toContain('...')
    expect(result).toBe(value)
  })
})

describe('AnnotationsSection — Empty State', () => {
  test('hasAnnotations is false when annotations is undefined', () => {
    expect(computeHasAnnotations(undefined)).toBe(false)
  })

  test('hasAnnotations is false when annotations is empty object', () => {
    expect(computeHasAnnotations({})).toBe(false)
  })

  test('hasAnnotations is true when annotations has entries', () => {
    expect(computeHasAnnotations({ 'key': 'value' })).toBe(true)
  })

  test('allEntries is empty array when annotations is undefined', () => {
    expect(computeAllEntries(undefined)).toEqual([])
  })

  test('allEntries is empty array when annotations is empty object', () => {
    expect(computeAllEntries({})).toEqual([])
  })
})

describe('AnnotationsSection — Copy Formatting', () => {
  test('formats annotation as key=value', () => {
    const result = formatAnnotationCopy('app', 'myapp')
    expect(result).toBe('app=myapp')
  })

  test('handles annotations with slashes in key', () => {
    const result = formatAnnotationCopy('kubernetes.io/version', 'v1.28')
    expect(result).toBe('kubernetes.io/version=v1.28')
  })

  test('handles long values', () => {
    const longValue = 'x'.repeat(200)
    const result = formatAnnotationCopy('key', longValue)
    expect(result).toContain('key=')
    expect(result).toContain(longValue)
  })

  test('handles values with newlines', () => {
    const result = formatAnnotationCopy('config', 'line1\nline2\nline3')
    expect(result).toBe('config=line1\nline2\nline3')
  })

  test('handles empty values', () => {
    const result = formatAnnotationCopy('key', '')
    expect(result).toBe('key=')
  })

  test('preserves exact key and value', () => {
    const key = 'kubectl.kubernetes.io/restartedAt'
    const value = '2026-03-22T10:30:00Z'
    const result = formatAnnotationCopy(key, value)
    expect(result).toBe(`${key}=${value}`)
  })
})

describe('AnnotationsSection — Integration Scenarios', () => {
  test('handles realistic Kubernetes annotations', () => {
    const annotations = {
      'kubectl.kubernetes.io/last-applied-configuration': '{"apiVersion":"v1",...}',
      'deployment.kubernetes.io/revision': '5',
      'kubernetes.io/description': 'A pod for testing',
    }
    const allEntries = computeAllEntries(annotations)

    // Should be sorted
    expect(allEntries[0][0]).toBe('deployment.kubernetes.io/revision')
    expect(allEntries[1][0]).toBe('kubectl.kubernetes.io/last-applied-configuration')
    expect(allEntries[2][0]).toBe('kubernetes.io/description')
  })

  test('handles mixed short and truncated values', () => {
    const annotations = {
      'short': 'value',
      'long': 'a'.repeat(150),
      'medium': 'b'.repeat(50),
    }
    const allEntries = computeAllEntries(annotations)

    // Sorted: 'long' < 'medium' < 'short'
    // First value is 150 'a's, which gets truncated to 100 'a's + '...'
    expect(displayValue(allEntries[0][1], false)).toBe('a'.repeat(100) + '...')
    expect(displayValue(allEntries[1][1], false)).toBe('b'.repeat(50))
    expect(displayValue(allEntries[2][1], false)).toBe('value')

    // When expanded, all values shown untruncated
    expect(displayValue(allEntries[0][1], true)).toBe('a'.repeat(150))
  })

  test('filters displayed entries correctly for many annotations', () => {
    const annotations: Record<string, string> = {}
    for (let i = 1; i <= 10; i++) {
      annotations[`annotation-${String(i).padStart(2, '0')}`] = `value-${i}`
    }

    const allEntries = computeAllEntries(annotations)
    const canToggle = computeCanToggle(allEntries)
    const visibleCollapsed = computeVisibleEntries(allEntries, canToggle, false)
    const visibleExpanded = computeVisibleEntries(allEntries, canToggle, true)

    expect(allEntries).toHaveLength(10)
    expect(canToggle).toBe(true)
    expect(visibleCollapsed).toHaveLength(3)
    expect(visibleExpanded).toHaveLength(10)

    // Check correct entries are shown
    expect(visibleCollapsed[0][0]).toBe('annotation-01')
    expect(visibleCollapsed[1][0]).toBe('annotation-02')
    expect(visibleCollapsed[2][0]).toBe('annotation-03')
  })
})
