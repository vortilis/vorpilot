/**
 * useCloudContextSignIn — the sign-in of a cluster through its cloud's CLI,
 * from the cluster page and the unavailable-cluster body (Desktop): Go runs
 * `aws sso login` or `gcloud auth login` as the identity the context's exec
 * plugin acts as (CloudSignInContext), which opens the browser. Afterwards
 * the cluster is checked again, and so is every other cluster acting as the
 * same identity that does not serve: one sign-in serves them all.
 *
 * Before any of it the page asks Go for the identity's state
 * (useCloudIdentityState, CloudSignInState): how it signs in, and whether
 * its cloud session holds. Only an identity that signs in in the browser
 * whose session does not hold is offered the sign-in; one whose session
 * holds while the cluster rejects it is not waiting for a sign-in at all —
 * the cluster does not let it in (clusterFixes says so).
 *
 * The state lives at module scope: Go runs one sign-in at a time, so every
 * page sees the same one (the wizard's own sign-in it does not see: Go
 * refuses a second one in words). A failed sign-in's sentence stays with its
 * context until the next try; it and the identity's state go when the
 * cluster leaves the catalog (forgetCloudSignIn); the state is asked again
 * after a sign-in from here, on Retry, and once half a minute old when the
 * cluster's check ends. A cancelled sign-in says nothing.
 */
import { computed, ref, watch, type ComputedRef, type Ref } from 'vue'
import { useClustersStore } from '@/stores/clustersStore'
import { isDesktopMode } from '@/composables/usePlatform'
import { CancelCloudSignIn, CloudSignInContext, CloudSignInState } from '../../../wailsjs/go/backend/ScoutBackend'
import { parseCloudError } from '@/features/cloud/cloudModel'
import type { ClusterProblem } from './lib/clusterFixes'

/** An identity's state as the page reads it; empty fields while asked or unknown. */
export interface CloudIdentityState {
  /** 'browser', 'keys', 'service', or ''. */
  kind: string
  /** 'valid', 'expired', 'unknown', or ''. */
  session: string
  /** What a cluster maps the identity as (an AWS role or user ARN, a Google account); '' when not known. */
  principal: string
  /** 'role', 'user', 'account', or ''. */
  principalKind: string
}

const UNKNOWN: CloudIdentityState = { kind: '', session: '', principal: '', principalKind: '' }

/**
 * How long an identity's state stands on a page: a sign-in made in a
 * terminal or another app changes it, and a page asks again only when the
 * cluster's check ends (or Retry forgets it).
 */
const STATE_TTL_MS = 30_000

/** The context whose sign-in runs ('' for none). */
const running = ref('')
/** The last failed sign-in's sentence, by context. */
const errors = ref(new Map<string, string>())
/** The identity's state, by context, as asked at (the one before while asked again). */
const states = ref(new Map<string, { state: CloudIdentityState; at: number }>())

function setError(context: string, message: string): void {
  if (!message && !errors.value.has(context)) return
  const next = new Map(errors.value)
  if (message) next.set(context, message)
  else next.delete(context)
  errors.value = next
}

/** Drops the identity's state of contexts, so it is asked again. */
function forgetStates(contexts: string[]): void {
  if (!contexts.some(c => states.value.has(c))) return
  const next = new Map(states.value)
  for (const context of contexts) next.delete(context)
  states.value = next
}

/** Drops what a cluster that left the catalog had here (useCatalogMembership). */
export function forgetCloudSignIn(context: string): void {
  setError(context, '')
  forgetStates([context])
}

/** Asks for context's identity state again (Retry: the person may have signed in elsewhere). */
export function refreshCloudIdentity(context: string): void {
  forgetStates([context])
}

/**
 * The state of context's identity (empty until known), asked of Go while
 * need() holds — on the Desktop, for a cloud CLI's plugin of a cluster that
 * does not serve, between its checks — and again once STATE_TTL_MS old or
 * forgotten. A failed ask keeps what was known.
 */
export function useCloudIdentityState(context: () => string, need: () => boolean): ComputedRef<CloudIdentityState> {
  watch([context, need, () => states.value.has(context())], ([name, needed]) => {
    if (!needed || !isDesktopMode()) return
    const read = states.value.get(name)
    if (read && Date.now() - read.at < STATE_TTL_MS) return
    const known = read?.state ?? UNKNOWN
    states.value = new Map(states.value).set(name, { state: known, at: Date.now() })
    CloudSignInState(name)
      .then(state => {
        const read: CloudIdentityState = {
          kind: state.kind, session: state.session, principal: state.principal ?? '', principalKind: state.principalKind ?? '',
        }
        states.value = new Map(states.value).set(name, { state: read, at: Date.now() })
      })
      .catch(() => { /* what was known stands until the next ask */ })
  }, { immediate: true })
  return computed(() => states.value.get(context())?.state ?? UNKNOWN)
}

/** Ends context's sign-in, if it is the one that runs. */
export async function cancelCloudSignInOf(context: string): Promise<void> {
  if (context && running.value === context) await CancelCloudSignIn()
}

const SERVING = new Set(['CLUSTER_STATUS_HEALTHY', 'CLUSTER_STATUS_DEGRADED'])

export function useCloudContextSignIn(context: () => string) {
  const clustersStore = useClustersStore()

  /** This context's sign-in runs. */
  const signingIn = computed(() => running.value !== '' && running.value === context())
  /** A sign-in runs, this context's or another's. */
  const busy = computed(() => running.value !== '')
  const error = computed(() => errors.value.get(context()) ?? '')

  /** Signs context in; resolves when the sign-in ends, true when it succeeded. */
  async function signIn(): Promise<boolean> {
    const name = context()
    if (running.value) return false
    running.value = name
    setError(name, '')
    let served: string[]
    try {
      served = await CloudSignInContext(name)
    } catch (e) {
      const { code, message } = parseCloudError(e)
      if (code !== 'cancelled') setError(name, message)
      return false
    } finally {
      running.value = ''
    }
    const checked = (served ?? [name]).filter(other => {
      const status = clustersStore.getCluster(other)?.status
      return other === name || (status && !SERVING.has(status))
    })
    forgetStates(checked) // their session holds now: a refusal after this is the cluster's
    for (const other of checked) void clustersStore.probeCluster(other)
    return true
  }

  return { signingIn, busy, error, signIn, cancel: () => cancelCloudSignInOf(context()) }
}

/**
 * What a page shows around ClusterCloudSignIn: whether it is offered (the
 * problem says so, on the Desktop; and while its sign-in runs, whatever the
 * problem says meanwhile, so a check of the cluster does not take the button
 * and its sign-in away), the line beside it, whether Retry waits for a
 * sign-in, and the failed sign-in's sentence.
 */
export function useCloudSignInState(context: () => string, problem: Ref<ClusterProblem | null>) {
  const { signingIn, busy, error } = useCloudContextSignIn(context)
  const cloudSignIn = computed(() => isDesktopMode() && (signingIn.value || !!problem.value?.cloudSignIn))
  const cloudSignInHint = computed(() => (signingIn.value
    ? 'Finish the sign-in in the browser.'
    : 'Sign in opens a browser; then this cluster and the others signed in the same way are checked again.'))
  return { cloudSignIn, cloudSignInHint, signInBusy: busy, signInError: error }
}
