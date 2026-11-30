/**
 * clustersStore-openCluster.test.ts — the wake-time revalidator of the open
 * cluster: which cluster it asks for, and when it stays silent.
 */

import { describe, test, expect, vi } from 'vitest'
import { createOpenClusterRevalidator } from '../clustersStore-openCluster'

function makeClient() {
  return { forceRevalidateClusters: vi.fn().mockResolvedValue({ triggered: true, count: 1 }) }
}

describe('createOpenClusterRevalidator', () => {
  test('asks Scout for the cluster the source names at call time', () => {
    const client = makeClient()
    const revalidator = createOpenClusterRevalidator(client, true)
    let open: string | null = 'ctx-a'
    revalidator.setSource(() => open)

    open = 'ctx-b'
    revalidator.revalidate()

    expect(client.forceRevalidateClusters).toHaveBeenCalledExactlyOnceWith('ctx-b')
  })

  test('no source registered or no open cluster: no request', () => {
    const client = makeClient()
    const revalidator = createOpenClusterRevalidator(client, true)
    revalidator.revalidate()
    revalidator.setSource(() => null)
    revalidator.revalidate()

    expect(client.forceRevalidateClusters).not.toHaveBeenCalled()
  })

  test('off Wails or without the RPC: no request', () => {
    const client = makeClient()
    const offWails = createOpenClusterRevalidator(client, false)
    offWails.setSource(() => 'ctx-a')
    offWails.revalidate()
    expect(client.forceRevalidateClusters).not.toHaveBeenCalled()

    const noRpc = createOpenClusterRevalidator({}, true)
    noRpc.setSource(() => 'ctx-a')
    expect(() => noRpc.revalidate()).not.toThrow()
  })

  test('a failed request is logged, not thrown', async () => {
    const warn = vi.spyOn(console, 'warn').mockImplementation(() => {})
    const client = { forceRevalidateClusters: vi.fn().mockRejectedValue(new Error('NotFound')) }
    const revalidator = createOpenClusterRevalidator(client, true)
    revalidator.setSource(() => 'ctx-a')

    revalidator.revalidate()
    await Promise.resolve()
    await Promise.resolve()

    expect(warn).toHaveBeenCalled()
    warn.mockRestore()
  })
})
