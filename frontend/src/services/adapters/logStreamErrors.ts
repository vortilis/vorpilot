/**
 * logStreamErrors — what both transports read in a log stream's startup
 * failure that its gRPC code alone does not say.
 *
 * A cluster that rejected Scout's own credentials (HTTP 401) answers
 * FailedPrecondition, never Unauthenticated (that would sign the user out of
 * VorPilot). A cluster not ready yet answers the same code, and a log stream
 * retries that one until the cluster is ready; a rejected credential needs a
 * new sign-in first, so the stream stops on it. Scout tells the two apart by
 * this text in the status (k8sstatus.ClusterCredentialsRejected, pinned by
 * Scout's TestClusterCredentialsRejected_MatchesTheFrontend).
 */
export const CLUSTER_CREDENTIALS_REJECTED = 'the cluster rejected its credentials'

/**
 * The panel's text for a rejected credential: on Desktop it is the user's own
 * kubeconfig sign-in; on Server the server's, which an administrator renews.
 */
export const DESKTOP_CREDENTIALS_REJECTED_MESSAGE = 'The cluster rejected its credentials. Sign in to it again, then retry.'
export const SERVER_CREDENTIALS_REJECTED_MESSAGE =
  'The cluster rejected the server\'s credentials. Ask an administrator to renew them, then retry.'

/**
 * The panel's text for a request Scout refuses as invalid, such as one from an
 * address without a namespace. `reason` is Scout's own words, which Desktop
 * gets inside the text of the gRPC error.
 */
export function invalidLogRequestMessage(reason: string): string {
  return `The logs cannot be requested: ${reason.replace(/^.*\bdesc = /s, '')}.`
}

/** Whether a FailedPrecondition's text is Scout's rejected-credential answer. */
export function rejectsClusterCredentials(text: string): boolean {
  return text.includes(CLUSTER_CREDENTIALS_REJECTED)
}
