/**
 * Tests for useDetailActions composable, filterDetailActions, and resolveActionIcon.
 *
 * - filterDetailActions: pure function tests (no mocking needed)
 * - resolveActionIcon: icon map lookup tests
 * - useDetailActions: composable tests with mocked dependencies
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { ref } from 'vue'

// ─────────────────────────────────────────────────────────────────────────
// Mocks - must be set up before importing the composable
// ─────────────────────────────────────────────────────────────────────────

const mockExecuteActionById = vi.fn()

vi.mock('@/services/resourceActions', () => ({
  useResourceActions: () => ({
    executeActionById: mockExecuteActionById,
  }),
}))

const mockGetActionsForResourceType = vi.fn()

vi.mock('@/composables/keyboard', () => ({
  getActionsForResourceType: (...args: unknown[]) => mockGetActionsForResourceType(...args),
}))

// Import after mocks
import { filterDetailActions, useDetailActions } from '../useDetailActions'
import { resolveActionIcon } from '../actionIconMap'
import type { HotkeyDefinition } from '@/composables/keyboard'

// ─────────────────────────────────────────────────────────────────────────
// Test helpers
// ─────────────────────────────────────────────────────────────────────────

function makeAction(id: string): HotkeyDefinition {
  return {
    id,
    keys: [],
    label: id,
    context: 'resource-action',
    category: 'Actions',
  }
}

// ─────────────────────────────────────────────────────────────────────────
// filterDetailActions (pure function, uses mocked hotkeyRegistry)
// ─────────────────────────────────────────────────────────────────────────

describe('filterDetailActions', () => {
  beforeEach(() => {
    mockGetActionsForResourceType.mockReset()
  })

  test('excludes action.describe', () => {
    mockGetActionsForResourceType.mockReturnValue([
      makeAction('action.describe'),
      makeAction('action.logs'),
      makeAction('action.delete'),
    ])
    const actions = filterDetailActions('pods')
    const ids = actions.map(a => a.id)
    expect(ids).not.toContain('action.describe')
    expect(ids).toContain('action.logs')
    expect(ids).toContain('action.delete')
  })

  test('returns all non-excluded actions', () => {
    mockGetActionsForResourceType.mockReturnValue([
      makeAction('action.logs'),
      makeAction('action.exec'),
    ])
    const actions = filterDetailActions('pods')
    expect(actions).toHaveLength(2)
  })

  test('returns empty array when no actions available', () => {
    mockGetActionsForResourceType.mockReturnValue([])
    const actions = filterDetailActions('configmaps')
    expect(actions).toEqual([])
  })

  test('handles resource type with only describe action', () => {
    mockGetActionsForResourceType.mockReturnValue([
      makeAction('action.describe'),
    ])
    const actions = filterDetailActions('secrets')
    expect(actions).toEqual([])
  })
})

// ─────────────────────────────────────────────────────────────────────────
// useDetailActions composable
// ─────────────────────────────────────────────────────────────────────────

describe('useDetailActions', () => {
  beforeEach(() => {
    mockExecuteActionById.mockReset()
    mockGetActionsForResourceType.mockReset()
  })

  test('returns actions computed from resource type', () => {
    mockGetActionsForResourceType.mockReturnValue([
      makeAction('action.logs'),
      makeAction('action.describe'),
      makeAction('action.delete'),
    ])

    const { actions } = useDetailActions({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
      namespace: 'default',
    })

    const ids = actions.value.map(a => a.id)
    expect(ids).toContain('action.logs')
    expect(ids).toContain('action.delete')
    expect(ids).not.toContain('action.describe')
  })

  test('hasActions is true when actions exist', () => {
    mockGetActionsForResourceType.mockReturnValue([
      makeAction('action.logs'),
    ])

    const { hasActions } = useDetailActions({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
      namespace: 'default',
    })

    expect(hasActions.value).toBe(true)
  })

  test('hasActions is false when no actions exist', () => {
    mockGetActionsForResourceType.mockReturnValue([])

    const { hasActions } = useDetailActions({
      clusterId: 'cluster-1',
      resourceType: 'configmaps',
      name: 'my-cm',
      namespace: 'default',
    })

    expect(hasActions.value).toBe(false)
  })

  test('executeAction calls executeActionById with correct ResourceRef', () => {
    mockGetActionsForResourceType.mockReturnValue([
      makeAction('action.logs'),
    ])

    const { actions, executeAction } = useDetailActions({
      clusterId: 'cluster-1',
      resourceType: 'pods',
      name: 'my-pod',
      namespace: 'default',
    })

    executeAction(actions.value[0])

    expect(mockExecuteActionById).toHaveBeenCalledWith('action.logs', [
      {
        clusterId: 'cluster-1',
        kind: 'pods',
        name: 'my-pod',
        namespace: 'default',
      },
    ])
  })

  test('executeAction handles undefined namespace', () => {
    mockGetActionsForResourceType.mockReturnValue([
      makeAction('action.cordon'),
    ])

    const { actions, executeAction } = useDetailActions({
      clusterId: 'cluster-1',
      resourceType: 'nodes',
      name: 'node-1',
      namespace: undefined,
    })

    executeAction(actions.value[0])

    expect(mockExecuteActionById).toHaveBeenCalledWith('action.cordon', [
      {
        clusterId: 'cluster-1',
        kind: 'nodes',
        name: 'node-1',
        namespace: '',
      },
    ])
  })

  test('works with ref-based options', () => {
    mockGetActionsForResourceType.mockReturnValue([
      makeAction('action.delete'),
    ])

    const resourceType = ref('deployments')
    const { actions, executeAction } = useDetailActions({
      clusterId: ref('cluster-2'),
      resourceType,
      name: ref('my-deploy'),
      namespace: ref('production'),
    })

    executeAction(actions.value[0])

    expect(mockExecuteActionById).toHaveBeenCalledWith('action.delete', [
      {
        clusterId: 'cluster-2',
        kind: 'deployments',
        name: 'my-deploy',
        namespace: 'production',
      },
    ])
  })
})

// ─────────────────────────────────────────────────────────────────────────
// resolveActionIcon
// ─────────────────────────────────────────────────────────────────────────

describe('resolveActionIcon', () => {
  test('returns component for known icon names', () => {
    expect(resolveActionIcon('Terminal')).toBeDefined()
    expect(resolveActionIcon('Trash2')).toBeDefined()
    expect(resolveActionIcon('Pencil')).toBeDefined()
  })

  test('returns undefined for undefined', () => {
    expect(resolveActionIcon(undefined)).toBeUndefined()
  })

  test('returns undefined for unknown icon name', () => {
    expect(resolveActionIcon('NonExistentIcon')).toBeUndefined()
  })
})
