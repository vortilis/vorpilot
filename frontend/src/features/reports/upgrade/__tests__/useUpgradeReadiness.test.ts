/**
 * useUpgradeReadiness.test.ts — one check per cluster at a time, the report
 * kept per cluster until a forced recheck, a forgotten cluster's check
 * aborted and its late answer dropped, a failed recheck keeping the old
 * report, and a server that does not know the call said so plainly.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { Code, ConnectError } from '@connectrpc/connect'
import type { UpgradeReport } from '@/services/adapters/types-upgrade'
import { sampleReport } from './upgradeFixtures'

const checkUpgradeReadiness = vi.fn<(clusterId: string, signal?: AbortSignal) => Promise<UpgradeReport>>()
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => ({ checkUpgradeReadiness }) }))

import { forgetAllUpgradeReadiness, forgetUpgradeReadiness, useUpgradeReadiness } from '../useUpgradeReadiness'

function deferred<T>() {
  let resolve!: (value: T) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<T>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}

describe('useUpgradeReadiness', () => {
  beforeEach(() => {
    forgetAllUpgradeReadiness()
    checkUpgradeReadiness.mockReset()
  })

  it('checks once, keeps the report, rechecks only when forced', async () => {
    checkUpgradeReadiness.mockResolvedValue(sampleReport())
    const state = useUpgradeReadiness(ref('prod'))
    await state.check()
    await state.check()
    expect(checkUpgradeReadiness).toHaveBeenCalledTimes(1)
    expect(state.report.value?.serverVersion).toBe('v1.31.4-eks-a737599')
    await state.check(true)
    expect(checkUpgradeReadiness).toHaveBeenCalledTimes(2)
    expect(useUpgradeReadiness(ref('prod')).report.value, 'another mount sees it').not.toBeNull()
  })

  it('joins a running check instead of starting another', async () => {
    const pending = deferred<UpgradeReport>()
    checkUpgradeReadiness.mockReturnValue(pending.promise)
    const first = useUpgradeReadiness(ref('prod'))
    const running = first.check()
    await useUpgradeReadiness(ref('prod')).check(true)
    expect(first.loading.value).toBe(true)
    expect(checkUpgradeReadiness).toHaveBeenCalledTimes(1)
    pending.resolve(sampleReport())
    await running
    expect(first.loading.value).toBe(false)
  })

  it('aborts a forgotten cluster and drops its late answer', async () => {
    const pending = deferred<UpgradeReport>()
    checkUpgradeReadiness.mockReturnValue(pending.promise)
    const state = useUpgradeReadiness(ref('prod'))
    const running = state.check()
    const signal = checkUpgradeReadiness.mock.calls[0][1]
    forgetUpgradeReadiness('prod')
    expect(signal?.aborted).toBe(true)
    pending.resolve(sampleReport())
    await running
    expect(state.report.value).toBeNull()
  })

  it('keeps the old report when a recheck fails, and names an older server', async () => {
    checkUpgradeReadiness.mockResolvedValueOnce(sampleReport())
    const state = useUpgradeReadiness(ref('prod'))
    await state.check()
    checkUpgradeReadiness.mockRejectedValueOnce(new ConnectError('unknown method', Code.Unimplemented))
    await state.check(true)
    expect(state.report.value).not.toBeNull()
    expect(state.error.value).toContain('cannot check upgrades yet')
    checkUpgradeReadiness.mockRejectedValueOnce(new Error('rpc error: code = Unavailable desc = too many upgrade checks are running'))
    await state.check(true)
    expect(state.error.value).toBe('too many upgrade checks are running')
  })
})
