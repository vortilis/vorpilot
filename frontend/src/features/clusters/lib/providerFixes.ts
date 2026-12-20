/**
 * providerFixes.ts — the steps that fix a cluster's sign-in, per provider and
 * per sign-in program, as the cluster page prints them: a label, a command to
 * copy, a sentence. Built from the context name and the exec plugin's
 * arguments (clusterProvider.ts) with every kubeconfig value quoted and every
 * unknown one a placeholder (commandLine.ts).
 *
 * Commands that read or write the kubeconfig carry the app's KUBECONFIG when
 * Settings chose other files; `az aks get-credentials` does not read that
 * variable, so it gets `--file` with the first file instead.
 */
import type { backend } from '../../../../wailsjs/go/models'
import {
  argValue, execBase, hasArg, isOidcLogin, localClusterName,
  parseDoksContext, parseEksContext, parseGkeContext, type ProviderInfo,
} from './clusterProvider'
import { buildCommand, valueOr, type BuiltCommand, type CommandContext, type Word } from './commandLine'

/** One step of "How to fix". */
export interface FixStep {
  /** What the step does, one line. */
  label: string
  command?: BuiltCommand
  /** A sentence under the label (or instead of a command). */
  text?: string
  /** An in-app page the step leads to. */
  link?: { label: string; to: string }
  /** The terminal sign-in step: shown once, however many lists offer it. */
  terminal?: true
}

/** What the steps are built from. */
export interface FixContext {
  /** The kubeconfig context (the app's cluster key). */
  context: string
  provider: ProviderInfo
  exec?: backend.KubeconfigViewExec
  /** Name of the user's legacy auth-provider (gcp, azure, oidc), when it has one. */
  authProvider?: string
  command: CommandContext
  /** First file of the app's KUBECONFIG ("" with the default files). */
  firstKubeconfigFile: string
  /**
   * How a cloud CLI plugin's identity signs in, when the Desktop asked
   * (CloudSignInKind): 'keys' (an AWS profile with keys or a role) and
   * 'service' (a Google service account) get their own first step.
   */
  signInKind?: string
  /** What a cluster maps the plugin's identity as, when the Desktop read it (CloudSignInState). */
  principal?: CloudPrincipal
}

/** An identity as a cluster maps it: an AWS role or user ARN, a Google account. */
export interface CloudPrincipal {
  name: string
  /** 'role', 'user', 'account'. */
  kind: string
}

const cmd = (fc: FixContext, words: Word[], kubeconfig = false): BuiltCommand => buildCommand(words, fc.command, kubeconfig)

/** The universal step: run the exec plugin with a terminal. */
export function terminalSignInStep(fc: FixContext): FixStep {
  return {
    label: 'Sign in from a terminal',
    terminal: true,
    command: cmd(fc, ['kubectl', '--context', { value: fc.context }, 'get', '--raw', '/version'], true),
    text: 'The sign-in program runs with your terminal: it can show a link and a code, open a browser or ask for a one-time code. '
      + 'Needs kubectl, and works for programs that keep their credentials between runs. Then click Retry here.',
  }
}

/** Install the exec plugin the kubeconfig runs. */
export function installPluginStep(fc: FixContext): FixStep {
  const base = execBase(fc.exec?.command)
  const hint = fc.exec?.installHint?.trim()
  if (base === 'gke-gcloud-auth-plugin') {
    return { label: 'Install the GKE sign-in plugin', command: cmd(fc, ['gcloud', 'components', 'install', 'gke-gcloud-auth-plugin']), text: hint || undefined }
  }
  if (base === 'kubelogin' && fc.provider.id === 'aks') {
    return { label: 'Install kubelogin', command: cmd(fc, ['az', 'aks', 'install-cli']), text: hint || undefined }
  }
  return {
    label: `Install ${base || 'the sign-in program'}`,
    text: [hint, `The kubeconfig runs "${fc.exec?.command ?? ''}"; VorPilot looks for it on the PATH of your login shell.`]
      .filter(Boolean).join(' '),
  }
}

// ---------------------------------------------------------------- providers

/**
 * gke-gcloud-auth-plugin keeps the token it minted in its own cache file and
 * hands it out until the token's own expiry, without asking gcloud — even
 * after a fresh `gcloud auth login`, when the old grant was revoked. Deleting
 * the file makes the next run mint a token from the new sign-in.
 */
function gkeClearCacheStep(fc: FixContext): FixStep {
  const words: Word[] = fc.command.shell === 'powershell'
    ? ['Remove-Item', '-ErrorAction', 'SilentlyContinue', '$HOME\\.kube\\gke_gcloud_auth_plugin_cache']
    : ['rm', '-f', '~/.kube/gke_gcloud_auth_plugin_cache']
  return {
    label: 'Signed in and still rejected? Clear the plugin\'s token cache',
    command: cmd(fc, words),
    text: 'The plugin hands out the token it cached until that token expires, even after a new sign-in. '
      + 'The file sits next to your kubeconfig, ~/.kube by default. Then click Retry here.',
  }
}

function gkeSteps(fc: FixContext): FixStep[] {
  const adc = hasArg(fc.exec?.args, '--use_application_default_credentials')
  const parsed = parseGkeContext(fc.context)
  const signIn: FixStep = adc
    ? { label: 'Sign in to Google Cloud (application default credentials)', command: cmd(fc, ['gcloud', 'auth', 'application-default', 'login']) }
    : fc.signInKind === 'service'
      ? { label: 'Sign in the service account with its key', command: cmd(fc, ['gcloud', 'auth', 'activate-service-account', '--key-file', { placeholder: 'key-file' }]) }
      : { label: 'Sign in to Google Cloud', command: cmd(fc, ['gcloud', 'auth', 'login']), text: 'Without a browser on this computer, add --no-launch-browser.' }
  return [
    signIn,
    gkeClearCacheStep(fc),
    {
      label: 'If that does not help, get the cluster credentials again',
      command: cmd(fc, [
        'gcloud', 'container', 'clusters', 'get-credentials', valueOr(parsed?.cluster, 'cluster'),
        '--location', valueOr(parsed?.location, 'location'), '--project', valueOr(parsed?.project, 'project'),
      ], true),
    },
  ]
}

/** The AWS profile: --profile in args, a placeholder when AWS_PROFILE is set (value masked), else none. */
function awsProfile(fc: FixContext): Word[] {
  const profile = argValue(fc.exec?.args, ['--profile'])
  if (profile) return ['--profile', { value: profile }]
  if (fc.exec?.env?.includes('AWS_PROFILE')) return ['--profile', { placeholder: 'profile' }]
  return []
}

function eksUpdateKubeconfigStep(fc: FixContext): FixStep {
  const parsed = parseEksContext(fc.context)
  const args = fc.exec?.args
  const name = argValue(args, ['--cluster-name', '-i', '--cluster-id']) ?? parsed?.cluster
  const region = argValue(args, ['--region']) ?? parsed?.region
  const role = argValue(args, ['--role-arn', '--role', '-r'])
  return {
    label: 'If that does not help, get the cluster credentials again',
    command: cmd(fc, [
      'aws', 'eks', 'update-kubeconfig', '--name', valueOr(name, 'cluster'), '--region', valueOr(region, 'region'),
      ...awsProfile(fc), ...(role ? ['--role-arn', { value: role }] : []),
    ], true),
  }
}

function eksSteps(fc: FixContext): FixStep[] {
  if (fc.signInKind === 'keys') {
    return [
      {
        label: 'Check the profile\'s access keys',
        command: cmd(fc, ['aws', 'sts', 'get-caller-identity', ...awsProfile(fc)]),
        text: 'The profile signs in with access keys or a role, not with AWS IAM Identity Center (SSO): no sign-in renews them. '
          + 'If this answers, the keys work and the cluster does not let this identity in.',
      },
      eksUpdateKubeconfigStep(fc),
    ]
  }
  return [
    {
      label: 'Sign in to AWS',
      command: cmd(fc, ['aws', 'sso', 'login', ...awsProfile(fc)]),
      text: 'For AWS IAM Identity Center (SSO); add --use-device-code without a browser. With access keys instead, check them with: aws sts get-caller-identity',
    },
    eksUpdateKubeconfigStep(fc),
  ]
}

/**
 * What to give a cluster's administrator, for a cluster that refuses an
 * identity the cloud signs in.
 *
 * EKS, with the identity read: the aws-auth entry itself, in the section its
 * kind goes to — a role under mapRoles as rolearn, a user under mapUsers as
 * userarn; the other section ignores it without a word — then the check of
 * who the cluster sees. Without it: how to find the ARN, asked in the
 * entry's region (a profile's own region may not be enabled for its
 * account, and the call then fails). GKE: the account to grant.
 */
export function identityToMapSteps(fc: FixContext): FixStep[] {
  const principal = fc.principal
  if (fc.provider.id === 'gke' && principal) {
    return [{
      label: 'Give the administrator this account',
      text: `The cluster sees you as ${principal.name}: it needs an IAM role on the project, such as Kubernetes Engine Developer, `
        + 'or an RBAC binding in the cluster.',
    }]
  }
  if (fc.provider.id !== 'eks') return []
  if (!principal || (principal.kind !== 'role' && principal.kind !== 'user')) {
    const region = argValue(fc.exec?.args, ['--region'])
    return [{
      label: 'Find the identity to give the administrator',
      command: cmd(fc, ['aws', 'sts', 'get-caller-identity', ...awsProfile(fc), ...(region ? ['--region', { value: region }] : [])]),
      text: 'Its Arn is what aws-auth maps. For an assumed role (AWS IAM Identity Center among them) that is the role: '
        + 'arn:aws:iam::<account>:role/<name>, without the role\'s path and without the session after it.',
    }]
  }
  const role = principal.kind === 'role'
  const entry = role
    ? `- rolearn: ${principal.name}\n  username: {{SessionName}}\n  groups:\n    - <group>`
    : `- userarn: ${principal.name}\n  username: ${principal.name.slice(principal.name.lastIndexOf('/') + 1)}\n  groups:\n    - <group>`
  return [
    {
      label: `Give the administrator this aws-auth entry, for ${role ? 'mapRoles' : 'mapUsers'}`,
      command: { text: entry, placeholders: ['group'] },
      text: `The cluster sees you as ${principal.name}. In the aws-auth ConfigMap (kube-system) it goes under `
        + `${role ? 'mapRoles' : 'mapUsers'}: under ${role ? 'mapUsers' : 'mapRoles'} it is ignored. `
        + 'The group decides what you may do: system:masters is the whole cluster.',
    },
    {
      label: 'Then check who the cluster sees, and click Retry here',
      command: cmd(fc, ['kubectl', '--context', { value: fc.context }, 'auth', 'whoami'], true),
    },
  ]
}

/** kubelogin's login mode: --login=x, --login x or -l x; devicecode when absent. */
function kubeloginMode(args: readonly string[] | undefined): string {
  return argValue(args, ['--login', '-l']) ?? 'devicecode'
}

function aksGetCredentialsStep(fc: FixContext): FixStep {
  return {
    label: 'If that does not help, get the cluster credentials again',
    command: cmd(fc, [
      'az', 'aks', 'get-credentials', '--name', valueOr(fc.context.replace(/-admin$/, ''), 'cluster'),
      '--resource-group', { placeholder: 'resource-group' },
      ...(fc.firstKubeconfigFile ? ['--file', { value: fc.firstKubeconfigFile }] : []),
    ]),
    text: 'For a cluster with Microsoft Entra ID sign-in, convert the kubeconfig afterwards: kubelogin convert-kubeconfig -l azurecli',
  }
}

function aksSteps(fc: FixContext): FixStep[] {
  const mode = kubeloginMode(fc.exec?.args)
  if (mode === 'azurecli') {
    return [
      { label: 'Sign in to Azure', command: cmd(fc, ['az', 'login']), text: 'Without a browser on this computer, add --use-device-code.' },
      aksGetCredentialsStep(fc),
    ]
  }
  if (mode === 'devicecode' || mode === 'interactive') return [terminalSignInStep(fc), aksGetCredentialsStep(fc)]
  const env = fc.exec?.env?.length ? ` (${fc.exec.env.join(', ')})` : ''
  return [{
    label: 'Check the credentials kubelogin reads',
    text: `kubelogin signs in with "${mode}": its client secret, managed identity or token comes from the environment the kubeconfig sets${env}.`,
  }]
}

function doksSteps(fc: FixContext): FixStep[] {
  const args = fc.exec?.args ?? []
  const positional = args.filter(a => !a.startsWith('-') && !['kubernetes', 'cluster', 'kubeconfig', 'exec-credential'].includes(a))
  const id = positional[positional.length - 1] ?? parseDoksContext(fc.context)?.cluster
  return [
    { label: 'Sign in to DigitalOcean', command: cmd(fc, ['doctl', 'auth', 'init']) },
    { label: 'If that does not help, save the cluster credentials again', command: cmd(fc, ['doctl', 'kubernetes', 'cluster', 'kubeconfig', 'save', valueOr(id, 'cluster')], true) },
  ]
}

/**
 * OKE: a session token (`--auth security_token`) is refreshed or signed in
 * again; an API key is checked. The kubeconfig model masks the value of
 * `--auth` (its name reads as a secret), so a present but masked flag counts as
 * a session too — as does an error that says the session ended.
 */
function okeSteps(fc: FixContext, sessionEnded = false): FixStep[] {
  const args = fc.exec?.args
  const profile = argValue(args, ['--profile'])
  const profileWords: Word[] = profile ? ['--profile', { value: profile }] : []
  const auth = argValue(args, ['--auth'])
  if (sessionEnded || auth === 'security_token' || (auth === undefined && hasArg(args, '--auth'))) {
    return [
      { label: 'Refresh the Oracle Cloud session', command: cmd(fc, ['oci', 'session', 'refresh', ...profileWords]) },
      { label: 'If it has ended, sign in again', command: cmd(fc, ['oci', 'session', 'authenticate', ...profileWords]) },
    ]
  }
  return [{ label: 'Check the Oracle Cloud API key', text: 'The oci CLI signs in with the API key of its config file; check it with: oci iam region list' }]
}

function teleportSteps(fc: FixContext): FixStep[] {
  const proxy = argValue(fc.exec?.args, ['--proxy'])
  return [{
    label: 'Sign in to Teleport',
    command: cmd(fc, ['tsh', 'login', '--proxy', valueOr(proxy, 'proxy')]),
    text: 'Without a browser on this computer, add --browser=none.',
  }]
}

function oidcSteps(fc: FixContext): FixStep[] {
  return [{
    ...terminalSignInStep(fc),
    text: 'Without a browser on this computer, the kubeconfig can ask kubelogin for a code instead: add --grant-type=device-code '
      + '(or authcode-keyboard) to its arguments. Then click Retry here.',
  }]
}

/** A legacy auth-provider: gcp and azure were removed from client-go, oidc still signs in. */
function authProviderSteps(fc: FixContext): FixStep[] {
  switch (fc.authProvider) {
    case 'gcp': return [gkeSteps(fc)[1]]
    case 'azure': return [{ label: 'Convert the kubeconfig to kubelogin', command: cmd(fc, ['kubelogin', 'convert-kubeconfig', '-l', 'azurecli'], true) }]
    case 'oidc':
      return [{
        label: 'Get a new kubeconfig',
        text: "The oidc auth-provider keeps a refresh token in the kubeconfig; once it expires, issue the kubeconfig again. "
          + 'Signing in through kubectl oidc-login (an exec plugin) renews it by itself.',
      }]
    default: return []
  }
}

/**
 * The provider's own sign-in steps for the context's exec plugin (or legacy
 * auth-provider), or an empty list for one with no known steps.
 */
export function providerSignInSteps(fc: FixContext): FixStep[] {
  const exec = fc.exec
  if (!exec) return authProviderSteps(fc)
  const base = execBase(exec.command)
  if (isOidcLogin(exec.command, exec.args)) return oidcSteps(fc)
  if (base === 'gke-gcloud-auth-plugin') return gkeSteps(fc)
  if (base === 'aws' || base === 'aws-iam-authenticator') return eksSteps(fc)
  if (base === 'kubelogin') return aksSteps(fc)
  if (base === 'doctl') return doksSteps(fc)
  if (base === 'oci') return okeSteps(fc)
  if (base === 'yc') return [{ label: 'Sign in to Yandex Cloud', command: cmd(fc, ['yc', 'init']) }]
  if (base === 'tsh') return teleportSteps(fc)
  return []
}

/**
 * The provider an id's steps are for. An error text may name a provider the
 * cluster is not (an OAuth answer of any plugin, a generic "not logged in"):
 * its steps apply only to a cluster of that provider.
 */
const ID_PROVIDER: Record<string, ProviderInfo['id']> = {
  'gcloud-reauth': 'gke',
  'gcloud-adc': 'gke',
  'gke-gcp-provider-removed': 'gke',
  'aws-sso-expired': 'eks',
  'aws-no-credentials': 'eks',
  'aws-token-invalid': 'eks',
  'aws-sts-denied': 'eks',
  'azure-login': 'aks',
  'azure-provider-removed': 'aks',
  'doctl-token': 'doks',
  'exec-api-version': 'doks',
  'oci-session': 'oke',
  'yc-auth': 'yandex',
  'tsh-login': 'teleport',
}

/**
 * Steps by the classifier's id of the cluster's error, for a cluster of the
 * provider the id is about; an empty list otherwise (the caller falls back to
 * the error's category).
 */
export function classifiedSteps(fc: FixContext, id: string): FixStep[] {
  const provider = ID_PROVIDER[id]
  if (provider && provider !== fc.provider.id) return []
  switch (id) {
    case 'gcloud-reauth':
    case 'gke-gcp-provider-removed':
      return gkeSteps(fc)
    case 'gcloud-adc':
      return [{ label: 'Sign in to Google Cloud (application default credentials)', command: cmd(fc, ['gcloud', 'auth', 'application-default', 'login']) }]
    case 'aws-sso-expired':
      return eksSteps(fc)
    case 'aws-no-credentials':
      return [
        { label: 'Set up AWS credentials', command: cmd(fc, ['aws', 'configure', 'sso', ...awsProfile(fc)]), text: 'Or with access keys: aws configure' },
        eksUpdateKubeconfigStep(fc),
      ]
    case 'aws-token-invalid':
    case 'aws-sts-denied':
      return [{ label: 'Check which AWS identity signs in', command: cmd(fc, ['aws', 'sts', 'get-caller-identity', ...awsProfile(fc)]), text: 'The role or the keys it uses must be allowed to sign in to this cluster.' }]
    case 'azure-login':
      return [{ label: 'Sign in to Azure', command: cmd(fc, ['az', 'login']), text: 'Without a browser on this computer, add --use-device-code.' }, aksGetCredentialsStep(fc)]
    case 'azure-provider-removed':
      return [{ label: 'Convert the kubeconfig to kubelogin', command: cmd(fc, ['kubelogin', 'convert-kubeconfig', '-l', 'azurecli'], true) }]
    case 'doctl-token':
    case 'exec-api-version':
      return doksSteps(fc)
    case 'oci-session':
      return okeSteps(fc, true)
    case 'yc-auth':
      return [{ label: 'Sign in to Yandex Cloud', command: cmd(fc, ['yc', 'init']) }]
    case 'tsh-login':
      return teleportSteps(fc)
    case 'gke-plugin-missing':
    case 'aws-iam-authenticator-missing':
    case 'kubelogin-missing':
    case 'exec-not-found':
      return [installPluginStep(fc)]
    default:
      return []
  }
}

/** Steps for an expired client certificate, by the local tool that made the cluster. */
export function clientCertificateSteps(fc: FixContext): FixStep[] {
  if (fc.provider.id === 'k3d') {
    const name = valueOr(localClusterName(fc.context, 'k3d-') ?? fc.context, 'cluster')
    // k3d refuses to merge into a KUBECONFIG of several files: name the file.
    const merge: Word[] = fc.firstKubeconfigFile
      ? ['k3d', 'kubeconfig', 'merge', name, '--output', { value: fc.firstKubeconfigFile }]
      : ['k3d', 'kubeconfig', 'merge', name, '--kubeconfig-merge-default']
    return [
      { label: 'Restart the cluster (k3s renews its certificates when it starts)', command: cmd(fc, ['k3d', 'cluster', 'stop', name]) },
      { label: 'Start it again', command: cmd(fc, ['k3d', 'cluster', 'start', name]) },
      { label: 'Write the new credentials to the kubeconfig', command: cmd(fc, merge) },
    ]
  }
  if (fc.provider.id === 'kind') {
    const name = localClusterName(fc.context, 'kind-') ?? fc.context
    const node = valueOr(`${name}-control-plane`, 'node')
    return [
      { label: 'Renew the certificates on the control-plane node', command: cmd(fc, ['docker', 'exec', node, 'kubeadm', 'certs', 'renew', 'all']) },
      { label: 'Restart the node', command: cmd(fc, ['docker', 'restart', node]) },
      { label: 'Write the new credentials to the kubeconfig', command: cmd(fc, ['kind', 'export', 'kubeconfig', '--name', { value: name }], true) },
    ]
  }
  if (fc.provider.id === 'minikube') {
    return [{ label: 'Start the cluster again (minikube renews its certificates)', command: cmd(fc, ['minikube', 'start', '-p', { value: fc.context }], true) }]
  }
  return [{ label: 'Get a new kubeconfig', text: 'The client certificate cannot be renewed from here: ask whoever runs the cluster for new credentials.' }]
}

/**
 * Steps for an expired certificate the TLS check reports (x509): the API
 * server's, or the CA's in the kubeconfig. A local tool's restart renews the
 * server's too; elsewhere it is the administrator's to renew.
 */
export function serverCertificateSteps(fc: FixContext): FixStep[] {
  if (fc.provider.id === 'k3d' || fc.provider.id === 'kind' || fc.provider.id === 'minikube') return clientCertificateSteps(fc)
  return [{
    label: "Renew the API server's certificate",
    text: "The API server's certificate, or the CA certificate in the kubeconfig, has expired. The cluster's administrator "
      + 'renews it; fetch the kubeconfig again afterwards. If the date looks wrong, check this computer\'s clock.',
  }]
}
