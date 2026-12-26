import { describe, expect, test, vi } from 'vitest'
import { Code, ConnectError, type Client } from '@connectrpc/connect'
import type { ObservabilityService } from '@/gen/scout/v1/observability_pb.js'
import { watchPodLogs, watchControllerLogs } from '../grpcWeb-sessions'

vi.mock('@/composables/useSubscriptionLifecycle', () => ({
  useSubscriptionLifecycle: () => ({ register: () => 'test-sub', unregister: vi.fn() }),
}))

describe('gRPC-Web log stream end callback', () => {
  test('pod log end is reported and retry sinceTime replaces sinceSeconds', async () => {
    const watch = vi.fn(async function* (_request: unknown) {})
    const client = { watchPodLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEnd = vi.fn()
    watchPodLogs(client, new Set(), {
      clusterId: 'remote', namespace: 'ns', podName: 'pod',
      sinceSeconds: 300, sinceTime: '2026-09-28T18:00:00.122Z',
      timeoutSeconds: 7,
    }, vi.fn(), onEnd)

    await vi.waitFor(() => expect(onEnd).toHaveBeenCalledWith('closed'))
    expect(onEnd).toHaveBeenCalledOnce()
    const request = watch.mock.calls[0][0] as { options: { sinceSeconds?: bigint; sinceTime?: unknown; timeoutSeconds?: number } }
    expect(request.options.sinceSeconds).toBeUndefined()
    expect(request.options.sinceTime).toBeDefined()
    expect(request.options.timeoutSeconds).toBe(7)
  })

  test('controller transport error emits ERROR then reports end', async () => {
    const watch = vi.fn(async function* (_request: unknown) { throw new Error('network cut') })
    const client = { watchControllerLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEntry = vi.fn()
    const onEnd = vi.fn()
    watchControllerLogs(client, new Set(), {
      clusterId: 'remote', namespace: 'ns', controllerType: 'Deployment', controllerName: 'app',
      sinceSeconds: 300, sinceTime: '2026-09-28T18:00:00.122Z',
      timeoutSeconds: 9,
    }, onEntry, onEnd)

    await vi.waitFor(() => expect(onEnd).toHaveBeenCalledWith('error'))
    const request = watch.mock.calls[0][0] as { options: { sinceSeconds?: bigint; sinceTime?: unknown; timeoutSeconds?: number } }
    expect(request.options.sinceSeconds).toBeUndefined()
    expect(request.options.sinceTime).toBeDefined()
    expect(request.options.timeoutSeconds).toBe(9)
    expect(onEntry).toHaveBeenCalledWith(expect.objectContaining({ eventType: 'ERROR', errorMessage: 'network cut' }))
    expect(onEnd).toHaveBeenCalledOnce()
  })

  test('authentication failure is classified so the panel does not retry', async () => {
    const watch = vi.fn(async function* () { throw new ConnectError('expired', Code.Unauthenticated) })
    const client = { watchPodLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEntry = vi.fn()
    const onEnd = vi.fn()
    watchPodLogs(client, new Set(), {
      clusterId: 'remote', namespace: 'ns', podName: 'pod',
    }, onEntry, onEnd)

    await vi.waitFor(() => expect(onEnd).toHaveBeenCalledWith('error'))
    expect(onEntry).toHaveBeenCalledWith(expect.objectContaining({
      eventType: 'ERROR', errorCode: 'AUTHENTICATION_FAILED',
    }))
  })

  test('"401" inside a transport error is not an authentication failure', async () => {
    const watch = vi.fn(async function* () {
      throw new ConnectError('dial tcp 10.0.0.5:4010: connect: connection refused', Code.Unavailable)
    })
    const client = { watchPodLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEntry = vi.fn()
    const onEnd = vi.fn()
    watchPodLogs(client, new Set(), {
      clusterId: 'remote', namespace: 'ns', podName: 'pod',
    }, onEntry, onEnd)

    await vi.waitFor(() => expect(onEnd).toHaveBeenCalledWith('error'))
    expect(onEntry).toHaveBeenCalledWith(expect.objectContaining({ eventType: 'ERROR' }))
    expect(onEntry).not.toHaveBeenCalledWith(expect.objectContaining({ errorCode: 'AUTHENTICATION_FAILED' }))
  })

  test('missing pod transport status is classified as terminal', async () => {
    const watch = vi.fn(async function* () { throw new ConnectError('gone', Code.NotFound) })
    const client = { watchPodLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEntry = vi.fn()
    const onEnd = vi.fn()
    watchPodLogs(client, new Set(), {
      clusterId: 'remote', namespace: 'ns', podName: 'gone',
    }, onEntry, onEnd)
    await vi.waitFor(() => expect(onEnd).toHaveBeenCalledWith('error'))
    expect(onEntry).toHaveBeenCalledWith(expect.objectContaining({
      eventType: 'ERROR', errorCode: 'POD_NOT_FOUND', transportError: true,
    }))
  })

  test('explicit abort suppresses end notification', async () => {
    let release!: () => void
    const watch = vi.fn(async function* (_request: unknown) {
      await new Promise<void>(resolve => { release = resolve })
    })
    const client = { watchPodLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEnd = vi.fn()
    const unsubscribe = watchPodLogs(client, new Set(), {
      clusterId: 'remote', namespace: 'ns', podName: 'pod',
    }, vi.fn(), onEnd)
    await vi.waitFor(() => expect(release).toBeTypeOf('function'))
    unsubscribe()
    release()
    await vi.waitFor(() => expect(watch).toHaveBeenCalledOnce())
    await Promise.resolve()
    expect(onEnd).not.toHaveBeenCalled()
  })
})

describe('gRPC-Web log transport error classification', () => {
  test('Scout refusing the cluster reads as an unavailable cluster, not a missing pod', async () => {
    const refusal = new ConnectError('context "hidden" not found: cluster context not found', Code.NotFound)
    const watch = vi.fn(async function* (_request: unknown) { throw refusal })
    const client = { watchPodLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEntry = vi.fn()
    watchPodLogs(client, new Set(), { clusterId: 'hidden', namespace: 'ns', podName: 'p' }, onEntry, vi.fn())
    await vi.waitFor(() => expect(onEntry).toHaveBeenCalled())
    expect(onEntry.mock.calls[0][0]).toMatchObject({
      eventType: 'ERROR', transportError: true,
      errorCode: 'CLUSTER_UNAVAILABLE', errorMessage: 'This cluster is no longer available.',
    })
  })

  test('a request refused as invalid says so in words', async () => {
    const watch = vi.fn(async function* (_request: unknown) {
      throw new ConnectError('namespace is required', Code.InvalidArgument)
    })
    const client = { watchPodLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEntry = vi.fn()
    watchPodLogs(client, new Set(), { clusterId: 'c', namespace: '', podName: 'p' }, onEntry, vi.fn())
    await vi.waitFor(() => expect(onEntry).toHaveBeenCalled())
    expect(onEntry.mock.calls[0][0]).toMatchObject({
      errorCode: 'INVALID_REQUEST', errorMessage: 'The logs cannot be requested: namespace is required.',
    })
  })

  test('another NotFound is still a missing pod', async () => {
    const watch = vi.fn(async function* (_request: unknown) { throw new ConnectError('pods "p" not found', Code.NotFound) })
    const client = { watchPodLogs: watch } as unknown as Client<typeof ObservabilityService>
    const onEntry = vi.fn()
    watchPodLogs(client, new Set(), { clusterId: 'c', namespace: 'ns', podName: 'p' }, onEntry, vi.fn())
    await vi.waitFor(() => expect(onEntry).toHaveBeenCalled())
    expect(onEntry.mock.calls[0][0]).toMatchObject({ errorCode: 'POD_NOT_FOUND' })
    expect(onEntry.mock.calls[0][0].errorMessage).toContain('pods "p" not found')
  })
})
