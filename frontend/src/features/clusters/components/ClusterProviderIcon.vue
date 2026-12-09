<script setup lang="ts">
/**
 * ClusterProviderIcon — a cluster's provider as a small tile: the project's
 * own logo where its terms allow it in a product (Kubernetes, k3s, minikube —
 * sources and terms in the repository's NOTICE), otherwise a monogram (GKE, EKS, k3d…) in the
 * provider's brand colour. Cloud providers' icon sets are licensed for
 * diagrams and documentation only, so they get the monogram.
 */
import { computed } from 'vue'
import type { ProviderId, ProviderInfo } from '../lib/clusterProvider'
import kubernetesLogo from '../assets/providers/kubernetes.svg'
import k3sLogo from '../assets/providers/k3s.svg'
import minikubeLogo from '../assets/providers/minikube.svg'

const props = withDefaults(defineProps<{ provider: ProviderInfo; size?: 'sm' | 'md' }>(), { size: 'md' })

const LOGOS: Partial<Record<ProviderId, string>> = {
  kubernetes: kubernetesLogo,
  k3s: k3sLogo,
  minikube: minikubeLogo,
}

/** Monogram colours: the provider's brand colour, and a text colour readable on it. */
const COLORS: Partial<Record<ProviderId, { bg: string; fg: string }>> = {
  gke: { bg: '#4285F4', fg: '#FFFFFF' },
  eks: { bg: '#FF9900', fg: '#232F3E' },
  aks: { bg: '#0078D4', fg: '#FFFFFF' },
  doks: { bg: '#0080FF', fg: '#FFFFFF' },
  oke: { bg: '#C74634', fg: '#FFFFFF' },
  yandex: { bg: '#FC3F1D', fg: '#FFFFFF' },
  teleport: { bg: '#512FC9', fg: '#FFFFFF' },
  openshift: { bg: '#EE0000', fg: '#FFFFFF' },
  k3d: { bg: '#0DCEFF', fg: '#1A1A1A' },
  kind: { bg: '#00B7A5', fg: '#FFFFFF' },
  'docker-desktop': { bg: '#2496ED', fg: '#FFFFFF' },
  'rancher-desktop': { bg: '#2453FF', fg: '#FFFFFF' },
  rke2: { bg: '#2453FF', fg: '#FFFFFF' },
}

const logo = computed(() => LOGOS[props.provider.id])
const color = computed(() => COLORS[props.provider.id])
const box = computed(() => (props.size === 'sm' ? 'size-6' : 'size-9'))
</script>

<template>
  <img
    v-if="logo"
    :src="logo"
    :alt="provider.label"
    :title="provider.label"
    class="shrink-0 object-contain"
    :class="box"
    data-testid="cluster-provider-icon"
  >
  <span
    v-else
    class="inline-flex shrink-0 items-center justify-center rounded-md font-mono font-semibold"
    :class="[size === 'sm' ? 'h-6 min-w-6 px-1 text-[9px]' : 'h-9 min-w-9 px-1.5 text-[11px]', color ? '' : 'border bg-muted text-muted-foreground']"
    :style="color ? { backgroundColor: color.bg, color: color.fg } : undefined"
    :title="provider.label"
    role="img"
    :aria-label="provider.label"
    data-testid="cluster-provider-icon"
  >{{ provider.short }}</span>
</template>
