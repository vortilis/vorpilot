/**
 * ClusterPlaceholder - Shown when no cluster is selected. On Desktop, when
 * no cluster is listed because the kubeconfig files do not load, it says why
 * instead and leads to where that is fixed: Settings (choose other files) and
 * the Kubeconfig page (what is wrong, file by file). Files broken while
 * clusters are listed are said in the cluster switcher, not here.
 */
<script setup lang="ts">
import { useRouter } from 'vue-router'
import { FileX, Server } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { useKubeconfigLoadProblem } from './useKubeconfigLoadProblem'

const router = useRouter()
const { problem, noClusters } = useKubeconfigLoadProblem()
</script>

<template>
  <div class="flex h-full items-center justify-center">
    <div v-if="problem && noClusters" class="max-w-lg space-y-3 px-6 text-center" data-testid="kubeconfig-load-problem">
      <FileX class="mx-auto h-12 w-12 text-status-warning" />
      <p class="text-lg font-medium">The kubeconfig does not load</p>
      <p class="break-words font-mono text-xs text-muted-foreground">{{ problem }}</p>
      <p class="text-sm text-muted-foreground">
        No cluster is listed until the file is fixed or other files are chosen. A fixed file is picked up without a restart.
      </p>
      <div class="flex justify-center gap-2">
        <Button variant="outline" size="sm" data-testid="kubeconfig-load-problem-settings" @click="router.push('/settings')">
          Choose files in Settings
        </Button>
        <Button variant="outline" size="sm" data-testid="kubeconfig-load-problem-page" @click="router.push('/kubeconfig')">
          Open the Kubeconfig page
        </Button>
      </div>
    </div>
    <div v-else class="text-center text-muted-foreground">
      <Server class="mx-auto mb-4 h-12 w-12 opacity-50" />
      <p class="text-lg font-medium">Select a cluster</p>
      <p class="text-sm">Choose a cluster from the sidebar to view resources</p>
    </div>
  </div>
</template>
