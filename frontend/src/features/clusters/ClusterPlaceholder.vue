/**
 * ClusterPlaceholder - Shown when no cluster is selected. On Desktop, when
 * no cluster is listed because the kubeconfig files do not load, it says why
 * instead and leads to where that is fixed: Settings (choose other files) and
 * the Kubeconfig page (what is wrong, file by file). Files broken while
 * clusters are listed are said in the cluster switcher, not here. When the
 * files load but list no cluster, it offers the add-from-cloud wizard
 * (Desktop only: the cloud CLIs run on this machine). On a server an empty
 * list is not the user's to fix: it says who can, and does not ask to select.
 */
<script setup lang="ts">
import { useRouter } from 'vue-router'
import { CloudDownload, FileX, Server } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { isDesktopMode } from '@/composables/usePlatform'
import { useKubeconfigLoadProblem } from './useKubeconfigLoadProblem'

const router = useRouter()
const { problem, noClusters } = useKubeconfigLoadProblem()
const desktop = isDesktopMode()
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
    <div v-else-if="desktop && noClusters" class="space-y-3 text-center text-muted-foreground" data-testid="no-clusters">
      <Server class="mx-auto h-12 w-12 opacity-50" />
      <p class="text-lg font-medium">No cluster yet</p>
      <p class="text-sm">Add clusters of a cloud you use, or choose kubeconfig files in Settings.</p>
      <div class="flex justify-center gap-2">
        <Button size="sm" data-testid="no-clusters-add-from-cloud" @click="router.push('/kubeconfig/cloud')">
          <CloudDownload class="mr-2 size-4" />
          Add from cloud
        </Button>
        <Button variant="outline" size="sm" @click="router.push('/settings')">Choose files in Settings</Button>
      </div>
    </div>
    <div v-else-if="noClusters" class="text-center text-muted-foreground" data-testid="no-clusters-server">
      <Server class="mx-auto mb-4 h-12 w-12 opacity-50" />
      <p class="text-lg font-medium">No clusters yet</p>
      <p class="text-sm">Clusters appear here once an administrator connects them or gives you access.</p>
    </div>
    <div v-else class="text-center text-muted-foreground">
      <Server class="mx-auto mb-4 h-12 w-12 opacity-50" />
      <p class="text-lg font-medium">Select a cluster</p>
      <p class="text-sm">Choose a cluster from the sidebar to view resources</p>
    </div>
  </div>
</template>
