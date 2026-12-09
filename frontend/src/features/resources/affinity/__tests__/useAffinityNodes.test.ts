// useAffinityNodes.test.ts — the dialog's nodes: every page is read, a read
// the dialog left behind is dropped, and a refusal is told apart from an
// outage.
import { nextTick, ref } from 'vue'
import { ConnectError, Code } from '@connectrpc/connect'
import { flushPromises } from '@vue/test-utils'
import { beforeEach, describe, expect, test, vi } from 'vitest'
import { useAffinityNodes } from '../useAffinityNodes'

const client = { listResources: vi.fn() }
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => client }))

const node = (name: string) => ({ metadata: { name, labels: {} }, spec: {} })

describe('useAffinityNodes', () => {
  beforeEach(() => vi.clearAllMocks())

  test('reads every page', async () => {
    client.listResources
      .mockResolvedValueOnce({ items: [node('a')], continueToken: 't1' })
      .mockResolvedValueOnce({ items: [node('b')], continueToken: '' })
    const { nodes, state } = useAffinityNodes(() => 'c1', () => true)
    await flushPromises()

    expect(nodes.value.map(n => n.name)).toEqual(['a', 'b'])
    expect(state.value).toBe('ready')
    expect(client.listResources.mock.calls[1][0]).toMatchObject({ resourceType: 'nodes', continueToken: 't1' })
  })

  test('drops a read the dialog left behind', async () => {
    let release!: (page: unknown) => void
    client.listResources.mockReturnValueOnce(new Promise(res => { release = res }))
    const open = ref(true)
    const { nodes, state } = useAffinityNodes(() => 'c1', () => open.value)
    open.value = false
    await nextTick()
    release({ items: [node('late')], continueToken: '' })
    await flushPromises()

    expect(nodes.value).toEqual([])
    expect(state.value).toBe('idle')
  })

  test('tells no permission from an outage', async () => {
    client.listResources.mockRejectedValueOnce(new ConnectError('forbidden', Code.PermissionDenied))
    const denied = useAffinityNodes(() => 'c1', () => true)
    await flushPromises()
    expect(denied.state.value).toBe('no-access')

    client.listResources.mockRejectedValueOnce(new Error('connection refused'))
    const down = useAffinityNodes(() => 'c1', () => true)
    await flushPromises()
    expect(down.state.value).toBe('unavailable')
  })
})
