/**
 * Tests for TopologyExport: with nothing ticked the button does nothing, yet can
 * be pointed at and focused, so that it can say what it waits for.
 */
import { describe, expect, test } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'
import type { TopologyGraph, TopologyNode } from '@/services/adapters/types'
import { useTopologySelection } from '../../composables/useTopologySelection'
import ManifestExportDialog from '../ManifestExportDialog.vue'
import TopologyExport from '../TopologyExport.vue'

const graph = { rootId: 'a', edges: [], nodes: [{ id: 'a' }, { id: 'b' }] as TopologyNode[] } satisfies TopologyGraph

describe('TopologyExport', () => {
  test('off until something is ticked, then of what is', async () => {
    const selection = useTopologySelection(ref(graph))
    const wrapper = mount(TopologyExport, {
      props: { clusterId: 'c', graph, selection }, global: { stubs: { ManifestExportDialog: true } },
    })
    const button = wrapper.get('[data-testid="topology-export"]')
    const dialog = wrapper.getComponent(ManifestExportDialog)
    expect(button.text()).toBe('Export manifest')
    expect(button.attributes()).toMatchObject({ 'aria-disabled': 'true' })
    expect(button.attributes()).not.toHaveProperty('disabled')
    await button.trigger('click')
    expect(dialog.props('open')).toBe(false)

    selection.toggle('b')
    await nextTick()
    expect(button.text()).toBe('Export manifest (1)')
    expect(button.attributes('aria-disabled')).toBe('false')
    await button.trigger('click')
    expect(dialog.props()).toMatchObject({ open: true, nodes: [{ id: 'b' }] })
  })
})
