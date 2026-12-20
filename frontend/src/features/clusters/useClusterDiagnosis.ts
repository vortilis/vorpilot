/**
 * useClusterDiagnosis — one cluster as the cluster page and the unavailable
 * body show it: its catalog record, its kubeconfig context, provider,
 * problem (clusterFixes) and kubeconfig warnings. For a cloud CLI's plugin
 * of a cluster that does not serve it asks for the identity's state — how it
 * signs in, whether its cloud session holds (useCloudIdentityState) — so the
 * steps fit the identity and a refusal by the cluster is told from an
 * expired sign-in.
 *
 * The printed commands follow this computer: PowerShell quoting on Windows,
 * POSIX elsewhere, and the KUBECONFIG the app runs with (Settings may choose
 * other files than the default; the app sets the variable only in its own
 * process). That value is read once per app run — it changes only with a
 * restart.
 */
import { computed, ref, type ComputedRef, type Ref } from 'vue'
import { useClustersStore } from '@/stores/clustersStore'
import { isDesktopMode, isMac, isWindows } from '@/composables/usePlatform'
import type { ClusterInfo } from '@/services/adapters/types'
import { GetKubeconfigSettings } from '../../../wailsjs/go/backend/ScoutBackend'
import { detectProvider, type ProviderInfo } from './lib/clusterProvider'
import { diagnoseCluster, kubeconfigWarnings, type ClusterProblem, type Platform } from './lib/clusterFixes'
import type { CommandContext } from './lib/commandLine'
import type { ContextKubeconfig } from './lib/kubeconfigContexts'
import { useCloudIdentityState } from './useCloudContextSignIn'

const SERVING = new Set(['CLUSTER_STATUS_HEALTHY', 'CLUSTER_STATUS_DEGRADED'])

/** The app's KUBECONFIG ("" for the default files), loaded once. */
const kubeconfigEnv = ref('')
let kubeconfigEnvLoad: Promise<void> | null = null

function loadKubeconfigEnv(): void {
  if (kubeconfigEnvLoad || !isDesktopMode()) return
  kubeconfigEnvLoad = GetKubeconfigSettings()
    .then(settings => { kubeconfigEnv.value = settings.envValue ?? '' })
    .catch(() => { kubeconfigEnv.value = '' })
}

export function currentPlatform(): Platform {
  if (isWindows()) return 'windows'
  return isMac() ? 'mac' : 'linux'
}

/** How commands are printed on this computer. */
export function useCommandContext(): ComputedRef<CommandContext & { firstFile: string }> {
  loadKubeconfigEnv()
  const windows = isWindows()
  return computed(() => {
    const env = kubeconfigEnv.value
    return {
      shell: windows ? 'powershell' : 'posix',
      kubeconfig: env,
      firstFile: env ? env.split(windows ? ';' : ':')[0] : '',
    }
  })
}

export interface ClusterDiagnosis {
  cluster: ComputedRef<ClusterInfo | undefined>
  kube: ComputedRef<ContextKubeconfig | undefined>
  provider: ComputedRef<ProviderInfo>
  probing: ComputedRef<boolean>
  problem: ComputedRef<ClusterProblem | null>
  warnings: ComputedRef<string[]>
}

/** Provider of a context from its record and kubeconfig entry. */
export function providerOf(context: string, cluster: ClusterInfo | undefined, kube: ContextKubeconfig | undefined): ProviderInfo {
  return detectProvider({
    context,
    server: kube?.cluster?.server || cluster?.server,
    version: cluster?.version,
    execCommand: kube?.user?.exec?.command,
    execArgs: kube?.user?.exec?.args,
    caCommonName: kube?.cluster?.ca?.commonName,
  })
}

export function useClusterDiagnosis(
  context: () => string,
  kubeById: () => Map<string, ContextKubeconfig>,
  now: Ref<number> = ref(Date.now()),
): ClusterDiagnosis {
  const clustersStore = useClustersStore()
  const commands = useCommandContext()
  const platform = currentPlatform()

  const cluster = computed(() => clustersStore.getCluster(context()))
  const kube = computed(() => kubeById().get(context()))
  const provider = computed(() => providerOf(context(), cluster.value, kube.value))
  const probing = computed(() => clustersStore.probing.has(context()))
  const serving = computed(() => SERVING.has(cluster.value?.status ?? ''))
  const identity = useCloudIdentityState(
    context,
    () => !!kube.value?.user?.exec?.cloudSignIn && !!cluster.value && !serving.value && !probing.value,
  )
  const problem = computed(() => {
    const record = cluster.value
    if (!record) return null
    return diagnoseCluster({
      cluster: record, probing: probing.value, kube: kube.value, provider: provider.value,
      command: commands.value, platform, firstKubeconfigFile: commands.value.firstFile, now: now.value,
      cloudSignInKind: identity.value.kind, cloudSession: identity.value.session,
      cloudPrincipal: identity.value.principal ? { name: identity.value.principal, kind: identity.value.principalKind } : undefined,
    })
  })
  const warnings = computed(() => kubeconfigWarnings(kube.value, now.value))

  return { cluster, kube, provider, probing, problem, warnings }
}
