/**
 * useTopologySelection.spec.ts - Unit tests for topology multi-select composable
 *
 * Tests toggle/clear/isSelected/hasSelection/selectedCount logic,
 * and the graph watch behavior that clears selection on graph change.
 */
import { describe, test, expect } from 'vitest'
import { ref, nextTick } from 'vue'
import { useTopologySelection } from './useTopologySelection'
import type { TopologyGraph } from '@/services/adapters/types'

function makeGraph(rootId = 'root'): TopologyGraph {
  return { rootId, nodes: [], edges: [] }
}

describe('useTopologySelection', () => {
  // ─── toggle ─────────────────────────────────────────────────────────────────

  test('adds id on first toggle', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')

    expect(sel.selectedIds.value.has('node-a')).toBe(true)
  })

  test('removes id on second toggle (deselect)', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')
    sel.toggle('node-a')

    expect(sel.selectedIds.value.has('node-a')).toBe(false)
  })

  test('toggle creates new Set reference (reactivity)', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    const before = sel.selectedIds.value
    sel.toggle('node-a')
    const after = sel.selectedIds.value

    expect(after).not.toBe(before)
  })

  // ─── isSelected ─────────────────────────────────────────────────────────────

  test('returns true for selected id', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')

    expect(sel.isSelected('node-a')).toBe(true)
  })

  test('returns false for unselected id', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    expect(sel.isSelected('node-a')).toBe(false)
  })

  // ─── hasSelection / selectedCount ────────────────────────────────────────────

  test('hasSelection is false when empty', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    expect(sel.hasSelection.value).toBe(false)
  })

  test('hasSelection is true after toggle', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')

    expect(sel.hasSelection.value).toBe(true)
  })

  test('selectedCount reflects Set size', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')
    sel.toggle('node-b')
    sel.toggle('node-c')

    expect(sel.selectedCount.value).toBe(3)

    sel.toggle('node-b')  // deselect

    expect(sel.selectedCount.value).toBe(2)
  })

  // ─── clear ───────────────────────────────────────────────────────────────────

  test('clear empties selection', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')
    sel.toggle('node-b')
    sel.clear()

    expect(sel.selectedIds.value.size).toBe(0)
  })

  test('hasSelection is false after clear', () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')
    sel.clear()

    expect(sel.hasSelection.value).toBe(false)
  })

  // ─── graph watch ─────────────────────────────────────────────────────────────

  test('clears selection when graph ref changes to new value', async () => {
    const graph = ref<TopologyGraph | null>(null)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')
    expect(sel.hasSelection.value).toBe(true)

    graph.value = makeGraph('new-root')
    await nextTick()

    expect(sel.selectedIds.value.size).toBe(0)
    expect(sel.hasSelection.value).toBe(false)
  })

  test('clears selection when graph ref changes to null', async () => {
    const graph = ref<TopologyGraph | null>(makeGraph())
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')
    expect(sel.hasSelection.value).toBe(true)

    graph.value = null
    await nextTick()

    expect(sel.selectedIds.value.size).toBe(0)
  })

  test('does not clear selection when graph ref value mutates (same ref)', async () => {
    // NOTE: watch() with no { deep: true } only fires on ref assignment, not deep mutation
    const graphObj = makeGraph()
    const graph = ref<TopologyGraph | null>(graphObj)
    const sel = useTopologySelection(graph)

    sel.toggle('node-a')

    // Mutate internals (not a new ref assignment) — watch should NOT fire
    graphObj.rootId = 'mutated-root'
    await nextTick()

    // Selection should still be intact because watch is shallow
    expect(sel.selectedIds.value.has('node-a')).toBe(true)
  })
})
