/**
 * clusterProvider.ts — what kind of cluster a kubeconfig context is (GKE, EKS,
 * AKS, k3d, …) and what its names and exec arguments say about it, for the
 * cluster page's icon and for the commands that fix its sign-in.
 *
 * Detection takes the first answer of: the exec plugin's command, the API
 * server's host, the context name's shape (the names the providers' own
 * tools write: `gke_<project>_<location>_<cluster>`, an EKS ARN, `do-<region>-
 * <cluster>`, `k3d-<name>`, …), the CA's common name, then the version's
 * suffix. Everything here is a hint: a renamed context or a custom plugin
 * falls through to plain "Kubernetes".
 *
 * Exec arguments arrive with secret values replaced by `<hidden>`; a hidden
 * value is never returned as a value (argValue gives undefined for it).
 */

/** Value the kubeconfig model puts in place of a masked argument. */
export const HIDDEN_ARG = '<hidden>'

export type ProviderId =
  | 'gke' | 'eks' | 'aks' | 'doks' | 'oke' | 'yandex' | 'teleport' | 'openshift'
  | 'k3d' | 'kind' | 'minikube' | 'docker-desktop' | 'orbstack' | 'rancher-desktop'
  | 'k3s' | 'rke2' | 'kubernetes'

export interface ProviderInfo {
  id: ProviderId
  /** Full name: "Google Kubernetes Engine". */
  label: string
  /** Two or three letters for the monogram icon. */
  short: string
}

const PROVIDERS: Record<ProviderId, ProviderInfo> = {
  gke: { id: 'gke', label: 'Google Kubernetes Engine', short: 'GKE' },
  eks: { id: 'eks', label: 'Amazon EKS', short: 'EKS' },
  aks: { id: 'aks', label: 'Azure Kubernetes Service', short: 'AKS' },
  doks: { id: 'doks', label: 'DigitalOcean Kubernetes', short: 'DO' },
  oke: { id: 'oke', label: 'Oracle Kubernetes Engine', short: 'OKE' },
  yandex: { id: 'yandex', label: 'Yandex Managed Kubernetes', short: 'YC' },
  teleport: { id: 'teleport', label: 'Teleport', short: 'TP' },
  openshift: { id: 'openshift', label: 'OpenShift', short: 'OS' },
  k3d: { id: 'k3d', label: 'k3d', short: 'k3d' },
  kind: { id: 'kind', label: 'kind', short: 'kd' },
  minikube: { id: 'minikube', label: 'minikube', short: 'mk' },
  'docker-desktop': { id: 'docker-desktop', label: 'Docker Desktop', short: 'DD' },
  orbstack: { id: 'orbstack', label: 'OrbStack', short: 'Orb' },
  'rancher-desktop': { id: 'rancher-desktop', label: 'Rancher Desktop', short: 'RD' },
  k3s: { id: 'k3s', label: 'k3s', short: 'k3s' },
  rke2: { id: 'rke2', label: 'RKE2', short: 'RKE' },
  kubernetes: { id: 'kubernetes', label: 'Kubernetes', short: 'K8s' },
}

/** What detection reads; every field is optional. */
export interface ProviderInput {
  context: string
  server?: string
  version?: string
  execCommand?: string
  execArgs?: string[]
  /** Common name of the cluster's CA certificate. */
  caCommonName?: string
}

/** The command's last path element, lower-cased, without `.exe`. */
export function execBase(command: string | undefined): string {
  if (!command) return ''
  const base = command.slice(Math.max(command.lastIndexOf('/'), command.lastIndexOf('\\')) + 1)
  return base.toLowerCase().replace(/\.exe$/, '')
}

/**
 * The value of the first of `names` in args: `--flag=value` or `--flag value`.
 * Undefined when absent, empty or hidden.
 */
export function argValue(args: readonly string[] | undefined, names: readonly string[]): string | undefined {
  if (!args) return undefined
  for (let i = 0; i < args.length; i++) {
    const arg = args[i]
    for (const name of names) {
      let value: string | undefined
      if (arg === name) value = args[i + 1]
      else if (arg.startsWith(`${name}=`)) value = arg.slice(name.length + 1)
      if (value !== undefined) return value === '' || value === HIDDEN_ARG || value.startsWith('-') ? undefined : value
    }
  }
  return undefined
}

/** True when args hold the flag, alone or with a value. */
export function hasArg(args: readonly string[] | undefined, name: string): boolean {
  return !!args?.some(a => a === name || a.startsWith(`${name}=`))
}

/** The context names the providers' tools write, parsed. */
export interface GkeContext { project: string; location: string; cluster: string }
export interface EksContext { partition: string; region: string; account: string; cluster: string }

export function parseGkeContext(context: string): GkeContext | undefined {
  const parts = context.split('_')
  if (parts.length !== 4 || parts[0] !== 'gke' || parts.slice(1).some(p => p === '')) return undefined
  return { project: parts[1], location: parts[2], cluster: parts[3] }
}

export function parseEksContext(context: string): EksContext | undefined {
  const match = /^arn:(aws|aws-cn|aws-us-gov):eks:([a-z0-9-]+):(\d+):cluster\/(.+)$/.exec(context)
  if (!match) return undefined
  return { partition: match[1], region: match[2], account: match[3], cluster: match[4] }
}

/** `do-<region>-<cluster>`, as doctl writes it. */
export function parseDoksContext(context: string): { region: string; cluster: string } | undefined {
  const match = /^do-([a-z]+\d+)-(.+)$/.exec(context)
  return match ? { region: match[1], cluster: match[2] } : undefined
}

/** The name after a local tool's prefix: `k3d-dev` → `dev`. */
export function localClusterName(context: string, prefix: 'k3d-' | 'kind-'): string | undefined {
  return context.startsWith(prefix) && context.length > prefix.length ? context.slice(prefix.length) : undefined
}

/** True for int128's kubelogin (OIDC) as opposed to Azure's kubelogin: both are called kubelogin. */
export function isOidcLogin(command: string | undefined, args: readonly string[] | undefined): boolean {
  const base = execBase(command)
  if (base === 'kubectl') return !!args?.includes('oidc-login')
  if (base === 'oidc-login' || base === 'kubectl-oidc_login') return true
  return base === 'kubelogin' && hasArg(args, '--oidc-issuer-url')
}

function hostOf(server: string | undefined): string {
  if (!server) return ''
  try {
    return new URL(server).hostname.toLowerCase()
  } catch {
    return ''
  }
}

function byExec(command: string | undefined, args: readonly string[] | undefined): ProviderId | undefined {
  const base = execBase(command)
  if (base === 'gke-gcloud-auth-plugin') return 'gke'
  if (base === 'aws-iam-authenticator' || (base === 'aws' && args?.includes('eks'))) return 'eks'
  if (base === 'kubelogin' && !isOidcLogin(command, args)) return 'aks'
  if (base === 'doctl') return 'doks'
  if (base === 'oci') return 'oke'
  if (base === 'yc') return 'yandex'
  if (base === 'tsh') return 'teleport'
  return undefined
}

function byHost(host: string): ProviderId | undefined {
  if (/\.eks\.amazonaws\.com(\.cn)?$/.test(host)) return 'eks'
  if (host.endsWith('.azmk8s.io')) return 'aks'
  if (host.endsWith('.gke.goog')) return 'gke'
  if (host.endsWith('.k8s.ondigitalocean.com')) return 'doks'
  return undefined
}

function byContext(context: string): ProviderId | undefined {
  if (parseGkeContext(context)) return 'gke'
  if (parseEksContext(context)) return 'eks'
  if (parseDoksContext(context)) return 'doks'
  if (localClusterName(context, 'k3d-')) return 'k3d'
  if (localClusterName(context, 'kind-')) return 'kind'
  if (context === 'minikube') return 'minikube'
  if (context === 'docker-desktop' || context === 'docker-for-desktop') return 'docker-desktop'
  if (context === 'orbstack') return 'orbstack'
  if (context === 'rancher-desktop') return 'rancher-desktop'
  // `oc login` names contexts <project>/api-<host>:<port>/<user>.
  if (/^[^/]*\/api-[^/]+:\d+\/.+$/.test(context)) return 'openshift'
  return undefined
}

function byVersion(version: string | undefined): ProviderId | undefined {
  if (!version) return undefined
  if (version.includes('-gke.')) return 'gke'
  if (version.includes('-eks-')) return 'eks'
  if (version.includes('+k3s')) return 'k3s'
  if (version.includes('+rke2')) return 'rke2'
  return undefined
}

export function detectProvider(input: ProviderInput): ProviderInfo {
  const id = byExec(input.execCommand, input.execArgs)
    ?? byHost(hostOf(input.server))
    ?? byContext(input.context)
    ?? (input.caCommonName === 'minikubeCA' ? 'minikube' : undefined)
    ?? byVersion(input.version)
    ?? 'kubernetes'
  return PROVIDERS[id]
}
