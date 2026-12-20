/**
 * useCloudContextSignIn.test.ts - a cluster's sign-in through its cloud's CLI
 * over mocked bindings: after it, the cluster and the other clusters acting
 * as the same identity that do not serve are checked again (not the serving
 * ones); a failed sign-in's sentence stays with its context until the cluster
 * leaves the catalog, a cancelled one says nothing; one sign-in at a time;
 * the button stays while its sign-in runs, a check meanwhile or not, offers
 * Cancel, and cancels the sign-in it started (only that one) when it goes;
 * the state around it is the Desktop's only; the identity's state (how it
 * signs in, its session) is asked once while needed and again after a
 * sign-in from here, and stays unknown when Go cannot tell.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const CloudSignInContext = vi.fn()
const CancelCloudSignIn = vi.fn()
const CloudSignInState = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  CloudSignInContext: (context: string) => CloudSignInContext(context),
  CancelCloudSignIn: () => CancelCloudSignIn(),
  CloudSignInState: (context: string) => CloudSignInState(context),
}))

const statuses: Record<string, string> = {}
const probeCluster = vi.fn()
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({
    getCluster: (context: string) => (statuses[context] ? { context, status: statuses[context] } : undefined),
    probeCluster: (context: string) => probeCluster(context),
  }),
}))

let desktop = true
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => desktop }))

const {
  forgetCloudSignIn, refreshCloudIdentity, useCloudContextSignIn, useCloudIdentityState, useCloudSignInState,
} = await import('../useCloudContextSignIn')
const { default: ClusterCloudSignIn } = await import('../components/ClusterCloudSignIn.vue')
const { default: ClusterStatusBadge } = await import('../components/ClusterStatusBadge.vue')

/** A sign-in the test ends: answer resolves it, refuse rejects it. */
function pendingSignIn(): { answer: (served: string[]) => void; refuse: (error: string) => void } {
  let answer: (served: string[]) => void = () => {}
  let refuse: (error: string) => void = () => {}
  CloudSignInContext.mockReturnValue(new Promise<string[]>((resolve, reject) => {
    answer = resolve
    refuse = (error) => reject(new Error(error))
  }))
  return { answer: (s) => answer(s), refuse: (e) => refuse(e) }
}

describe('useCloudContextSignIn', () => {
  beforeEach(() => {
    CloudSignInContext.mockReset()
    CancelCloudSignIn.mockReset().mockResolvedValue(undefined)
    probeCluster.mockReset()
    desktop = true
    for (const key of Object.keys(statuses)) delete statuses[key]
  })

  it('checks the cluster and the others of the identity that do not serve, after the sign-in', async () => {
    Object.assign(statuses, { one: 'CLUSTER_STATUS_UNHEALTHY', two: 'CLUSTER_STATUS_UNHEALTHY', three: 'CLUSTER_STATUS_HEALTHY' })
    const signIn = useCloudContextSignIn(() => 'one')
    const other = useCloudContextSignIn(() => 'two')
    const pending = pendingSignIn()
    const done = signIn.signIn()
    expect([signIn.signingIn.value, other.signingIn.value, other.busy.value]).toEqual([true, false, true])
    await other.signIn() // one at a time: refused here, not in Go
    expect(CloudSignInContext).toHaveBeenCalledOnce()
    pending.answer(['one', 'three', 'two'])
    await done
    expect(probeCluster.mock.calls.map(c => c[0])).toEqual(['one', 'two'])
    expect(signIn.busy.value).toBe(false)
  })

  it('keeps a failed sign-in\'s sentence with its context; a cancelled one says nothing', async () => {
    const failed = useCloudContextSignIn(() => 'failing')
    let pending = pendingSignIn()
    let done = failed.signIn()
    pending.refuse('failed: profile dev does not sign in with AWS IAM Identity Center (SSO)')
    await done
    expect(failed.error.value).toBe('profile dev does not sign in with AWS IAM Identity Center (SSO)')
    expect(useCloudContextSignIn(() => 'elsewhere').error.value).toBe('')
    expect(probeCluster).not.toHaveBeenCalled()

    const cancelled = useCloudContextSignIn(() => 'cancelled')
    pending = pendingSignIn()
    done = cancelled.signIn()
    await cancelled.cancel()
    expect(CancelCloudSignIn).toHaveBeenCalledOnce()
    pending.refuse('cancelled: cancelled')
    await done
    expect(cancelled.error.value).toBe('')
  })

  it('offers its state on the Desktop only, when the problem asks for it', () => {
    const problem = ref({ cloudSignIn: true } as never)
    expect(useCloudSignInState(() => 'c', problem).cloudSignIn.value).toBe(true)
    desktop = false
    expect(useCloudSignInState(() => 'c', problem).cloudSignIn.value).toBe(false)
  })

  it('keeps the button while its sign-in runs, whatever a check of the cluster says meanwhile', async () => {
    const problem = ref<{ cloudSignIn?: boolean } | null>({ cloudSignIn: true })
    const state = useCloudSignInState(() => 'held', problem as never)
    const pending = pendingSignIn()
    const done = useCloudContextSignIn(() => 'held').signIn()
    problem.value = { cloudSignIn: false } // "Connecting..." while a probe runs
    expect([state.cloudSignIn.value, state.signInBusy.value]).toEqual([true, true])
    pending.answer(['held'])
    await done
    expect(state.cloudSignIn.value).toBe(false)
  })

  it('asks for the identity\'s state once, while needed, and again after a sign-in from here', async () => {
    CloudSignInState.mockReset()
      .mockResolvedValueOnce({ kind: 'browser', session: 'expired' })
      .mockResolvedValue({ kind: 'browser', session: 'valid' })
    const needed = ref(false)
    const state = useCloudIdentityState(() => 'stated', () => needed.value)
    expect(CloudSignInState).not.toHaveBeenCalled()
    needed.value = true
    await flushPromises()
    expect(state.value).toMatchObject({ kind: 'browser', session: 'expired' })
    useCloudIdentityState(() => 'stated', () => true) // another page: the answer stands
    await flushPromises()
    expect(CloudSignInState).toHaveBeenCalledOnce()

    const pending = pendingSignIn()
    const done = useCloudContextSignIn(() => 'stated').signIn()
    pending.answer(['stated'])
    await done
    await flushPromises()
    expect(state.value).toMatchObject({ kind: 'browser', session: 'valid' })
    forgetCloudSignIn('stated')
  })

  it('asks again once half a minute old when a check ends, and at once on Retry', async () => {
    CloudSignInState.mockReset().mockResolvedValue({ kind: 'browser', session: 'expired' })
    const checking = ref(false)
    useCloudIdentityState(() => 'aged', () => !checking.value)
    await flushPromises()
    expect(CloudSignInState).toHaveBeenCalledOnce()
    checking.value = true
    await flushPromises()
    checking.value = false // a fresh answer stands after a check
    await flushPromises()
    expect(CloudSignInState).toHaveBeenCalledOnce()
    vi.spyOn(Date, 'now').mockReturnValue(Date.now() + 31_000)
    checking.value = true
    await flushPromises()
    checking.value = false
    await flushPromises()
    expect(CloudSignInState).toHaveBeenCalledTimes(2)
    refreshCloudIdentity('aged')
    await flushPromises()
    expect(CloudSignInState).toHaveBeenCalledTimes(3)
    vi.restoreAllMocks()
    forgetCloudSignIn('aged')
  })

  it('keeps an unknown state when Go cannot tell', async () => {
    CloudSignInState.mockReset().mockRejectedValue(new Error('failed: no'))
    const state = useCloudIdentityState(() => 'unknowable', () => true)
    await flushPromises()
    expect(state.value).toEqual({ kind: '', session: '', principal: '', principalKind: '' })
    forgetCloudSignIn('unknowable')
  })

  it('forgets a failed sign-in when its cluster leaves the catalog', async () => {
    const signIn = useCloudContextSignIn(() => 'gone')
    const pending = pendingSignIn()
    const done = signIn.signIn()
    pending.refuse('failed: no')
    await done
    expect(signIn.error.value).toBe('no')
    forgetCloudSignIn('gone')
    expect(signIn.error.value).toBe('')
  })
})

describe('ClusterCloudSignIn', () => {
  beforeEach(() => {
    CloudSignInContext.mockReset()
    CancelCloudSignIn.mockReset().mockResolvedValue(undefined)
  })
  afterEach(() => { document.body.innerHTML = '' })

  it('offers Cancel while its sign-in runs, and cancels it when it goes', async () => {
    const pending = pendingSignIn()
    const wrapper = mount(ClusterCloudSignIn, { props: { context: 'one', probing: false } })
    await wrapper.find('[data-testid="cluster-cloud-sign-in"]').trigger('click')
    expect(CloudSignInContext).toHaveBeenCalledWith('one')
    await wrapper.find('[data-testid="cluster-cloud-sign-in-cancel"]').trigger('click')
    expect(CancelCloudSignIn).toHaveBeenCalledOnce()
    wrapper.unmount()
    expect(CancelCloudSignIn).toHaveBeenCalledTimes(2)
    pending.refuse('cancelled: cancelled')
    await flushPromises()
  })

  it('cancels only the sign-in it started when it goes', async () => {
    const pending = pendingSignIn()
    const done = useCloudContextSignIn(() => 'one').signIn() // started on another page
    const wrapper = mount(ClusterCloudSignIn, { props: { context: 'one', probing: false } })
    expect(wrapper.find('[data-testid="cluster-cloud-sign-in-cancel"]').exists()).toBe(true)
    wrapper.unmount()
    expect(CancelCloudSignIn).not.toHaveBeenCalled()
    pending.answer(['one'])
    await done
  })

  it('a refusal reads as Access refused in the status, not Sign-in expired', () => {
    const cluster = { name: 'c', context: 'c', server: '', status: 'CLUSTER_STATUS_UNHEALTHY', reason: 'CLUSTER_STATUS_REASON_NEEDS_AUTH' }
    expect(mount(ClusterStatusBadge, { props: { cluster: cluster as never } }).text()).toBe('Sign-in expired')
    expect(mount(ClusterStatusBadge, { props: { cluster: cluster as never, refused: true } }).text()).toBe('Access refused')
  })

  it('waits while the cluster is being checked', () => {
    const wrapper = mount(ClusterCloudSignIn, { props: { context: 'one', probing: true } })
    expect(wrapper.find('[data-testid="cluster-cloud-sign-in"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })
})
