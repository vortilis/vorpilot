/**
 * clusterFixes.ts — why a cluster does not serve and what the user can do,
 * as the cluster page and the unavailable-cluster body show it: a title, the
 * cause in one sentence, and "How to fix" steps.
 *
 * The state matrix it follows:
 * - probe in flight → "Connecting…"; UNKNOWN → "Checking…";
 * - UNVERIFIED → sign-in needed (the exec plugin starts only on a click);
 * - UNHEALTHY + NEEDS_AUTH → sign-in expired. Scout sets it for any exec or
 *   auth-provider user on a 401, an anonymous 403 or a plugin killed by its
 *   timeout, with a fixed text: for a plugin that signs in silently the steps
 *   are the provider's own sign-in, the terminal (MFA, a code) and a hint that
 *   the identity may not be mapped to the cluster. On the Desktop a cloud
 *   CLI's identity whose session holds (the page asked) makes it access
 *   refused instead: the cluster does not let the identity in;
 * - UNHEALTHY with no text → the API server does not answer (Scout's
 *   reachability check found it unreachable);
 * - UNHEALTHY with text → the classifier's id picks the steps.
 * What the kubeconfig says decides first, before any error text: a sign-in
 * program that is not installed, an expired client certificate, token or CA.
 *
 * Pure: the page passes the cluster, the probe flag, the kubeconfig model of
 * the context, the provider and the command context.
 */
import type { ClusterInfo } from '@/services/adapters/types'
import { classifyClusterError, type ClassifiedError } from '@/services/clusterErrorClassifier'
import { clusterLabel } from '@/lib/clusterDisplay'
import { execBase, type ProviderInfo } from './clusterProvider'
import { buildCommand, valueOr, type CommandContext } from './commandLine'
import type { ContextKubeconfig } from './kubeconfigContexts'
import {
  classifiedSteps, clientCertificateSteps, identityToMapSteps, installPluginStep, providerSignInSteps,
  serverCertificateSteps, terminalSignInStep, type CloudPrincipal, type FixContext, type FixStep,
} from './providerFixes'

export type { FixStep } from './providerFixes'

export type ProblemKind = 'checking' | 'connecting' | 'sign-in-needed' | 'sign-in-expired' | 'no-answer' | 'failed'

export interface ClusterProblem {
  kind: ProblemKind
  title: string
  cause: string
  steps: FixStep[]
  /** The classifier's reading of the cluster's error text, when there is one. */
  classified?: ClassifiedError
  /**
   * Retry starts a sign-in that may open a browser (an exec plugin that may
   * ask, or an auth-provider): the action says "Sign in".
   */
  signIn: boolean
  /**
   * The sign-in is what is wrong and the plugin is a cloud CLI's own
   * (`aws eks get-token`, the GKE plugin): the Desktop signs in through that
   * CLI (useCloudContextSignIn), since the plugin cannot ask by itself.
   */
  cloudSignIn?: boolean
  /**
   * The cluster rejects an identity whose cloud session holds: it does not
   * let the identity in, no sign-in will change that. The page says it as an
   * error and the status as "Access refused".
   */
  refused?: boolean
}

/** How the context's user signs in, from the kubeconfig model. */
export type SignInKind = 'silent' | 'interactive' | 'unknown' | 'auth-provider' | 'static' | 'none'

export type Platform = 'mac' | 'windows' | 'linux'

export interface DiagnoseInput {
  cluster: ClusterInfo
  probing: boolean
  /** The context in the kubeconfig model (Desktop); absent while it loads. */
  kube?: ContextKubeconfig
  provider: ProviderInfo
  command: CommandContext
  platform: Platform
  /** First file of the app's KUBECONFIG ("" with the default files). */
  firstKubeconfigFile: string
  /** Now, in ms (dates certificates and tokens). */
  now: number
  /**
   * How the identity of a cloud CLI's plugin signs in (Desktop,
   * CloudSignInState): 'browser', 'keys', 'service'; '' or absent when not known.
   */
  cloudSignInKind?: string
  /** Whether that identity's cloud session holds: 'valid', 'expired', 'unknown'; '' or absent when not known. */
  cloudSession?: string
  /** What a cluster maps that identity as, when its session holds (CloudSignInState). */
  cloudPrincipal?: CloudPrincipal
}

export function signInKind(kube: ContextKubeconfig | undefined): SignInKind {
  const user = kube?.user
  if (!user) return kube ? 'none' : 'unknown'
  switch (user.auth) {
    case 'exec': {
      const interaction = user.exec?.interaction
      return interaction === 'silent' || interaction === 'interactive' ? interaction : 'unknown'
    }
    case 'auth-provider': return 'auth-provider'
    case 'token':
    case 'token-file':
    case 'client-certificate':
    case 'basic': return 'static'
    default: return 'none'
  }
}

function expired(rfc3339: string | undefined, now: number): boolean {
  if (!rfc3339) return false
  const at = Date.parse(rfc3339)
  return Number.isFinite(at) && at <= now
}

function day(rfc3339: string): string {
  return rfc3339.slice(0, 10)
}

/** The sign-in program's name for sentences: "gke-gcloud-auth-plugin", "the auth-provider". */
function programName(kube: ContextKubeconfig | undefined): string {
  const user = kube?.user
  if (user?.exec) return execBase(user.exec.command) || 'the sign-in program'
  if (user?.authProvider) return `the ${user.authProvider.name} auth-provider`
  return 'its sign-in program'
}

/** What the kubeconfig alone shows to be wrong; checked before any error text. */
function kubeconfigCause(input: DiagnoseInput, fc: FixContext): { cause: string; steps: FixStep[] } | undefined {
  const { kube, now } = input
  const user = kube?.user
  if (user?.exec && user.exec.command && !user.exec.path) {
    return { cause: `The sign-in program "${user.exec.command}" is not installed or not on the PATH.`, steps: [installPluginStep(fc)] }
  }
  const certificate = user?.certificate?.notAfter
  if (certificate && expired(certificate, now)) {
    return { cause: `The client certificate in the kubeconfig expired on ${day(certificate)}.`, steps: clientCertificateSteps(fc) }
  }
  const token = user?.token?.expires
  if (token && expired(token, now)) {
    return { cause: `The token in the kubeconfig expired on ${day(token)}.`, steps: staticCredentialSteps(input, fc) }
  }
  const ca = kube?.cluster?.ca?.notAfter
  if (ca && expired(ca, now)) {
    return {
      cause: `The cluster's CA certificate in the kubeconfig expired on ${day(ca)}.`,
      steps: [{ label: 'Get a new kubeconfig', text: 'The CA certificate is part of the cluster entry: fetch the cluster credentials again from its provider.' }],
    }
  }
  return undefined
}

/** Static credentials the cluster rejects or that expired, by how the user signs in. */
function staticCredentialSteps(input: DiagnoseInput, fc: FixContext): FixStep[] {
  const user = input.kube?.user
  switch (user?.auth) {
    case 'client-certificate':
      return clientCertificateSteps(fc)
    case 'token-file':
      return [{
        label: 'Put a new token in the file',
        text: `The token is read from ${user.tokenFile || 'the file the kubeconfig names'}: replace it with a valid one.`,
      }]
    case 'basic':
      return [{
        label: 'Use another way to sign in',
        text: 'Kubernetes removed basic authentication in 1.19: the kubeconfig needs a token, a client certificate or an exec plugin.',
      }]
  }
  if (input.provider.id === 'openshift') {
    const server = input.kube?.cluster?.server || input.cluster.server
    return [{
      label: 'Sign in to OpenShift again',
      command: buildCommand(['oc', 'login', '--server', valueOr(server, 'server')], fc.command, true),
    }]
  }
  return [{ label: 'Get a new token', text: 'The token is written in the kubeconfig: issue a new one where it came from and replace it.' }]
}

function networkSteps(input: DiagnoseInput, classified: ClassifiedError | undefined): FixStep[] {
  const steps: FixStep[] = [classified?.id === 'net-dns'
    ? { label: 'Check the cluster\'s name', text: 'Its name does not resolve: the cluster may have been deleted, or the name resolves only through a VPN\'s DNS.' }
    : { label: 'Check the network path to the cluster', text: 'Is the cluster running, and does it need a VPN? Then click Retry.' }]
  const proxy = input.kube?.cluster?.proxyUrl
  if (proxy) steps.push({ label: 'Check the proxy', text: `The kubeconfig sends this cluster's requests through ${proxy}.` })
  if (input.platform === 'mac' && classified?.id === 'net-no-route') {
    steps.push({
      label: 'Allow VorPilot on the local network',
      text: 'On macOS a cluster on your local network answers "no route to host" while VorPilot lacks the Local Network permission: '
        + 'System Settings → Privacy & Security → Local Network.',
    })
  }
  return steps
}

function stepsFor(classified: ClassifiedError, input: DiagnoseInput, fc: FixContext, kind: SignInKind): FixStep[] {
  const provider = classifiedSteps(fc, classified.id)
  if (provider.length > 0) return provider
  switch (classified.category) {
    case 'network':
      return networkSteps(input, classified)
    case 'certificate':
      // The TLS check's x509 error is about the server's certificate or the
      // kubeconfig's CA, never the client certificate (that is a 401).
      if (classified.id === 'cert-expired') return serverCertificateSteps(fc)
      if (classified.id === 'cert-not-yet-valid') return [{ label: 'Check the clock', text: "This computer's date and time must be right for certificates to be valid." }]
      return [{ label: 'Check the certificates', text: classified.solution }]
    case 'config':
      return [{ label: 'Fix the kubeconfig', text: classified.solution, link: { label: 'Open the Kubeconfig page', to: '/kubeconfig' } }]
    case 'permission':
      return [{ label: 'Ask for permissions', text: `${userName(input)} is not allowed to read what VorPilot checks. Ask the cluster's administrator.` }]
    case 'credentials':
      if (kind === 'static') return staticCredentialSteps(input, fc)
      if (kind === 'none') {
        return [{
          label: 'Give the context credentials',
          text: 'The context has no user with credentials, so its requests go anonymous.',
          link: { label: 'Open the Kubeconfig page', to: '/kubeconfig' },
        }]
      }
      return [...providerSignInSteps(fc), terminalSignInStep(fc)]
    default: {
      const retry = { label: 'Retry', text: 'Retry checks the cluster again; the full error is below.' }
      // An error of the sign-in program nobody recognised: its own steps may still help.
      if (fc.exec) return [...providerSignInSteps(fc), terminalSignInStep(fc), retry]
      return [...providerSignInSteps(fc), retry]
    }
  }
}

/** Who signs in, for sentences: the kubeconfig user, its certificate or token subject. */
function userName(input: DiagnoseInput): string {
  const user = input.kube?.user
  const name = user?.certificate?.commonName || user?.token?.subject || user?.username || user?.name
  return name ? `User "${name}"` : 'The kubeconfig user'
}

/**
 * The problem of a cluster that does not serve, or null for a HEALTHY or
 * DEGRADED one (it serves). For a cloud CLI's plugin whose sign-in is what
 * fails: refused when the identity's cloud session holds (the cluster does
 * not let it in), else cloudSignIn when the identity signs in in the browser.
 */
export function diagnoseCluster(input: DiagnoseInput): ClusterProblem | null {
  const problem = diagnoseProblem(input)
  if (!problem || !input.kube?.user?.exec?.cloudSignIn) return problem
  const signInFails = problem.kind === 'sign-in-expired'
    || (problem.kind === 'failed' && SIGN_IN_ERRORS.has(problem.classified?.id ?? ''))
  if (!signInFails) return problem
  if (input.cloudSession === 'valid') return refusedProblem(input, problem)
  problem.cloudSignIn = input.cloudSignInKind === 'browser'
  return problem
}

/**
 * A cluster that rejects an identity the cloud signs in: what most likely
 * keeps it out (the cluster's own mapping of identities), and who can change
 * it. The cloud's steps follow, should the session end meanwhile.
 */
function refusedProblem(input: DiagnoseInput, problem: ClusterProblem): ClusterProblem {
  const label = clusterLabel(input.cluster)
  const where = input.provider.id === 'eks'
    ? { cloud: 'AWS', what: 'its aws-auth ConfigMap or its access entries do not map this identity' }
    : input.provider.id === 'gke'
      ? { cloud: 'Google Cloud', what: 'this account lacks an IAM role on the project, or RBAC in the cluster' }
      : { cloud: 'the cloud', what: 'the cluster does not map this identity' }
  return {
    ...problem,
    kind: 'sign-in-expired',
    title: `Access refused for ${label}`,
    cause: `Signed in to ${where.cloud}, but the cluster does not let this identity in. `
      + `Most likely ${where.what}: ask the cluster's administrator.`,
    steps: [accessStep(false), ...identityToMapSteps(fixContextOf(input))],
    signIn: false,
    cloudSignIn: false,
    refused: true,
  }
}

function fixContextOf(input: DiagnoseInput): FixContext {
  const { cluster, kube } = input
  return {
    context: cluster.context, provider: input.provider, exec: kube?.user?.exec, authProvider: kube?.user?.authProvider?.name,
    command: input.command, firstKubeconfigFile: input.firstKubeconfigFile, signInKind: input.cloudSignInKind,
    principal: input.cloudPrincipal,
  }
}

/**
 * The classifier's ids a new sign-in may cure. Not a denied role or invalid
 * access keys (aws-sts-denied, aws-token-invalid): a sign-in leaves those as
 * they are.
 */
const SIGN_IN_ERRORS = new Set(['aws-sso-expired', 'aws-no-credentials', 'gcloud-reauth', 'exec-failed', 'token-expired', 'unauthorized'])

function diagnoseProblem(input: DiagnoseInput): ClusterProblem | null {
  const { cluster, kube } = input
  const label = clusterLabel(cluster)
  const kind = signInKind(kube)
  const fc = fixContextOf(input)
  // Without the model an UNVERIFIED or NEEDS_AUTH cluster is an exec sign-in.
  const asks = kind === 'interactive' || kind === 'unknown' || kind === 'auth-provider'
  const status = cluster.status

  if (status === 'CLUSTER_STATUS_HEALTHY' || status === 'CLUSTER_STATUS_DEGRADED') return null
  if (input.probing) {
    return {
      kind: 'connecting', title: `Connecting to ${label}…`, steps: [], signIn: asks,
      cause: asks ? 'A browser or the sign-in program may ask you to sign in.' : 'Checking the connection.',
    }
  }
  if (status === 'CLUSTER_STATUS_UNKNOWN') {
    return { kind: 'checking', title: `Checking ${label}…`, cause: 'VorPilot is checking the connection to this cluster.', steps: [], signIn: false }
  }

  const fromKubeconfig = kubeconfigCause(input, fc)

  if (status === 'CLUSTER_STATUS_UNVERIFIED') {
    return {
      kind: 'sign-in-needed', title: `Sign-in needed for ${label}`, signIn: true,
      cause: fromKubeconfig?.cause ?? `This cluster signs in through ${programName(kube)}; VorPilot starts the sign-in only when you ask for it.`,
      steps: fromKubeconfig?.steps ?? [...providerSignInSteps(fc), terminalSignInStep(fc)].filter(uniqueTerminal()),
    }
  }

  // UNHEALTHY
  if (fromKubeconfig) {
    return { kind: 'failed', title: `Couldn't connect to ${label}`, cause: fromKubeconfig.cause, steps: fromKubeconfig.steps, signIn: asks }
  }
  if (cluster.reason === 'CLUSTER_STATUS_REASON_NEEDS_AUTH') {
    if (kind === 'silent') {
      return {
        kind: 'sign-in-expired', title: `Sign-in rejected for ${label}`, signIn: false,
        cause: rejectedCause(input, programName(kube)),
        steps: rejectedSteps(fc).filter(uniqueTerminal()),
      }
    }
    return {
      kind: 'sign-in-expired', title: `Sign-in expired for ${label}`, signIn: true,
      cause: 'The sign-in ended. Sign in again to see live data.',
      steps: [...providerSignInSteps(fc), terminalSignInStep(fc)].filter(uniqueTerminal()),
    }
  }
  const text = cluster.errorMessage?.trim() ?? ''
  if (text === '') {
    return {
      kind: 'no-answer', title: `${label} does not answer`, signIn: asks,
      cause: "The cluster's API server does not answer: it may be down, or reachable only through a VPN.",
      steps: networkSteps(input, undefined),
    }
  }
  const classified = classifyClusterError(text)
  return {
    kind: 'failed', title: `Couldn't connect to ${label}`, classified, signIn: asks,
    cause: classified.id === 'unknown' ? 'The connection failed; the full error is below.' : `${classified.shortMessage}.`,
    steps: stepsFor(classified, input, fc, kind).filter(uniqueTerminal()),
  }
}

/**
 * Why a cluster rejects what a silent plugin returned, as far as the app
 * knows (a valid session makes it a refusal instead, refusedProblem).
 */
function rejectedCause(input: DiagnoseInput, program: string): string {
  if (input.cloudSignInKind === 'keys') {
    return `${program} signs in with the profile's access keys or role, and the cluster rejected the credentials it returned.`
  }
  return `${program} could not sign in, or the cluster rejected the credentials it returned.`
}

/** The step about the cluster's own mapping of identities; last, it says "Still rejected?". */
function accessStep(last: boolean): FixStep {
  const label = 'Check that your identity may use the cluster'
  return {
    label: last ? `Still rejected? ${label}` : label,
    text: 'The cloud may sign you in while the cluster does not know your identity: an EKS access entry or aws-auth mapping, '
      + 'GKE IAM, AKS role assignments. Ask the cluster\'s administrator.',
  }
}

/** The steps for a rejected silent plugin: the cloud's sign-in, the terminal, then the cluster's access. */
function rejectedSteps(fc: FixContext): FixStep[] {
  return [...providerSignInSteps(fc), terminalSignInStep(fc), accessStep(true)]
}

/** Keeps the first terminal sign-in step: provider steps may already hold one. */
function uniqueTerminal(): (step: FixStep) => boolean {
  let seen = false
  return step => {
    if (!step.terminal) return true
    if (seen) return false
    seen = true
    return true
  }
}

/** Days after which an expiry is announced ahead. */
const EXPIRY_WARNING_DAYS = 14

/**
 * What the kubeconfig shows ahead of any failure, for the card and the page:
 * a sign-in program that is not installed, a certificate, token or CA that
 * expired or expires soon.
 */
export function kubeconfigWarnings(kube: ContextKubeconfig | undefined, now: number): string[] {
  if (!kube) return []
  const warnings: string[] = []
  const exec = kube.user?.exec
  if (exec?.command && !exec.path) warnings.push(`Sign-in program "${execBase(exec.command)}" not found`)
  const soon = now + EXPIRY_WARNING_DAYS * 24 * 60 * 60 * 1000
  const dated: [string | undefined, string][] = [
    [kube.user?.certificate?.notAfter, 'Client certificate'],
    [kube.user?.token?.expires, 'Token'],
    [kube.cluster?.ca?.notAfter, 'CA certificate'],
  ]
  for (const [at, what] of dated) {
    if (!at) continue
    const ms = Date.parse(at)
    if (!Number.isFinite(ms)) continue
    if (ms <= now) warnings.push(`${what} expired on ${day(at)}`)
    else if (ms <= soon) warnings.push(`${what} expires on ${day(at)}`)
  }
  return warnings
}
