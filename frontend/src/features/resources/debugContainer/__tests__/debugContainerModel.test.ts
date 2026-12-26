/**
 * debugContainerModel.test.ts — targets, the start of an added container as the
 * live pod shows it, what kubectl does the same, and the hints for refusals.
 */
import { describe, it, expect } from 'vitest'
import {
  appliedProfileLabel, debugStart, debugTargets, defaultTarget, kubectlProfile, refusalHint, sharesNodeProcesses, type PodObject,
} from '../debugContainerModel'

type State = Record<string, unknown>
const RUNNING = { running: {} }
const CRASHED = { waiting: { reason: 'CrashLoopBackOff' } }

interface PodShape {
  uid?: string
  deleted?: boolean
  spec?: Record<string, unknown>
  containers?: Record<string, State>
  init?: Record<string, State>
  sidecars?: Record<string, State>
  debug?: Record<string, State>
}

function pod({ uid = 'u1', deleted, spec, containers = { app: RUNNING }, init = {}, sidecars = {}, debug = {} }: PodShape = {}): PodObject {
  const statuses = (states: Record<string, State>) => Object.entries(states).map(([name, state]) => ({ name, state }))
  return {
    metadata: { uid, ...(deleted ? { deletionTimestamp: '2026-01-01T00:00:00Z' } : {}) },
    spec: {
      containers: Object.keys(containers).map(name => ({ name })),
      initContainers: [
        ...Object.keys(sidecars).map(name => ({ name, restartPolicy: 'Always' })),
        ...Object.keys(init).map(name => ({ name })),
      ],
      ephemeralContainers: Object.keys(debug).map(name => ({ name })),
      ...spec,
    },
    status: {
      containerStatuses: statuses(containers),
      initContainerStatuses: [...statuses(sidecars), ...statuses(init)],
      ephemeralContainerStatuses: statuses(debug),
    },
  }
}

describe('the target', () => {
  it('is a running container, never another debug container', () => {
    const p = pod({ containers: { app: CRASHED, web: RUNNING }, sidecars: { proxy: RUNNING }, init: { setup: { terminated: {} } }, debug: { 'debugger-a': RUNNING } })
    expect(debugTargets(p).sort()).toEqual(['proxy', 'web'])
  })

  it('from a container: that one, or none when it does not run — not its neighbour', () => {
    const p = pod({ containers: { app: CRASHED, 'istio-proxy': RUNNING } })
    expect(defaultTarget(p, 'istio-proxy')).toBe('istio-proxy')
    expect(defaultTarget(p, 'app')).toBe('')
  })

  it('from the pod: its first running regular container, else none', () => {
    expect(defaultTarget(pod({ containers: { app: CRASHED, web: RUNNING }, sidecars: { proxy: RUNNING } }), undefined)).toBe('web')
    expect(defaultTarget(pod({ containers: { app: CRASHED }, sidecars: { proxy: RUNNING } }), undefined)).toBe('')
  })
})

describe('the start of the added container', () => {
  const added = { containerName: 'debugger-a', podUid: 'u1', appliedProfile: 'general' as const }
  const stateOf = (state: State) => debugStart(pod({ debug: { 'debugger-a': state } }), added, true)

  it('runs, or has nothing to tell while it starts as usual', () => {
    expect(stateOf(RUNNING)).toEqual({ state: 'running' })
    expect(stateOf({ waiting: { reason: 'ContainerCreating' } })).toEqual({ state: 'starting' })
    expect(debugStart(pod(), added, true)).toEqual({ state: 'starting' }) // the stream runs behind the write
  })

  it('tells why it waits: the kubelet keeps trying, so this is not the end', () => {
    expect(stateOf({ waiting: { reason: 'ImagePullBackOff', message: 'not found' } }))
      .toEqual({ state: 'starting', detail: 'ImagePullBackOff: not found' })
  })

  it('has failed once it ended: it is never started again', () => {
    const failed = stateOf({ terminated: { exitCode: 128, reason: 'StartError', message: 'exec: "/bin/sh": no such file' } })
    expect(failed.state).toBe('failed')
    expect(failed).toMatchObject({ detail: expect.stringContaining('code 128 (StartError: exec: "/bin/sh": no such file)') })
  })

  it('has failed when it was created and did not start, though the pod shows it as waiting', () => {
    expect(stateOf({ waiting: { reason: 'RunContainerError', message: 'exec: "/bin/sh": no such file' } })).toEqual({
      state: 'failed',
      detail: 'RunContainerError: exec: "/bin/sh": no such file. The image must have /bin/sh and sleep.',
    })
  })

  it('has failed when its image is no valid name: it cannot be changed any more', () => {
    expect(stateOf({ waiting: { reason: 'InvalidImageName', message: 'couldn\'t parse image name "BusyBox"' } }))
      .toEqual({ state: 'failed', detail: 'InvalidImageName: couldn\'t parse image name "BusyBox".' })
  })

  it('has failed when its pod is gone, replaced or going', () => {
    expect(debugStart(null, added, true).state).toBe('failed')
    expect(debugStart(pod({ uid: 'u2' }), added, true).state).toBe('failed')
    expect(debugStart(pod({ deleted: true }), added, true).state).toBe('failed')
  })

  it('waits while the stream still shows the time before the write', () => {
    expect(debugStart(pod({ uid: 'u0' }), added, false)).toEqual({ state: 'starting' })
    expect(debugStart(null, added, false)).toEqual({ state: 'starting' })
  })
})

describe('kubectlProfile', () => {
  it('has one only where kubectl ends up with the same user', () => {
    expect(kubectlProfile(pod(), 'automatic')).toBe('general')
    expect(kubectlProfile(pod(), 'general')).toBe('general')
    expect(kubectlProfile(pod(), 'networkAdmin')).toBe('netadmin')
    expect(kubectlProfile(pod(), 'restricted')).toBeNull()
    expect(kubectlProfile(pod({ spec: { securityContext: { runAsUser: 1000 } } }), 'general')).toBeNull()
    expect(kubectlProfile(pod({ spec: { securityContext: { runAsNonRoot: true } } }), 'general')).toBeNull()
    expect(kubectlProfile(pod({ spec: { securityContext: { runAsUser: 0 } } }), 'general')).toBe('general')
  })
})

describe('refusalHint', () => {
  const rbac = 'pods "web" is forbidden: User "ann" cannot patch resource "pods/ephemeralcontainers" in API group "" in the namespace "shop"'
  const podSecurity = 'pods "web" is forbidden: violates PodSecurity "baseline:latest": non-default capabilities'

  it('tells a missing permission from Pod Security: both answer 403', () => {
    expect(refusalHint(rbac, 'general', 'shop')).toContain('permission to patch pods/ephemeralcontainers in namespace shop')
    expect(refusalHint(podSecurity, 'general', 'shop')).toContain('Choose Automatic or Restricted')
  })

  it('does not advise a profile that was already tried', () => {
    for (const profile of ['automatic', 'restricted'] as const) {
      expect(refusalHint(podSecurity, profile, 'shop')).toContain('The pod itself does not meet')
    }
  })

  it('leaves any other refusal to its own text', () => {
    expect(refusalHint('admission webhook "policy" denied the request', 'general', 'shop')).toBe('')
  })
})

it('names the step of Automatic that is not in the list, and sees a shared node', () => {
  expect(appliedProfileLabel('baseline')).toBe('Root, no extra permissions')
  expect(appliedProfileLabel('general')).toBe('General')
  expect(sharesNodeProcesses(pod({ spec: { hostPID: true } }))).toBe(true)
  expect(sharesNodeProcesses(pod())).toBe(false)
})
