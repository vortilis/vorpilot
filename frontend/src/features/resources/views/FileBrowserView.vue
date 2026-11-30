<!-- FileBrowserView.vue - Routed view component for file browser (full-screen).
     The target (cluster, namespace, pod, container) is fixed for an instance:
     AppLayout keys detail views on it (routeViewKey), so a new
     target — a container switch included — is a fresh mount with its own
     container list. Accepted cost: a container switch fetches the
     pod manifest again, and the switcher shows once it arrives. -->
<script setup lang="ts">
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useKeyboardManager } from '@/composables/keyboard'
import type { HandlerContext } from '@/composables/keyboard/types'
import { useFileBrowserStore } from '@/stores/fileBrowserStore'
import { useScoutClient } from '@/services/scoutClient'
import FileBrowser from '../components/FileBrowser.vue'
import { Button } from '@/components/ui/button'
import { ArrowLeft, FolderOpen } from 'lucide-vue-next'

const route = useRoute()
const router = useRouter()
const store = useFileBrowserStore()
const manager = useKeyboardManager()
const client = useScoutClient()

// Extract route params (safe access for query params that could be string | null | (string | null)[])
const clusterId = computed(() => route.params.cluster as string)
const namespace = computed<string | undefined>(() => {
  const ns = route.query.ns
  if (Array.isArray(ns)) return ns[0] ?? undefined
  return ns ?? undefined
})
const podName = computed(() => route.params.name as string)

// Container from query param (same pattern as ExecView)
// Route: /c/:cluster/pods/:name/files?ns=X&container=Y
const container = computed(() => {
  const c = route.query.container
  if (Array.isArray(c)) return c[0] ?? ''
  return c ?? ''
})

// Containers list - fetched on mount for container switcher
// NOTE: We fetch from manifest because ResourceRef doesn't include container list.
// This is loaded async, so initially empty. FileBrowser handles loading state.
const containers = ref<string[]>([])

// Validate container exists
const isValidContainer = computed(() => !!container.value)

// Keyboard layer for navigation
// NOTE: Using concrete key handlers (Escape, Backspace) instead of wildcard '*'.
// Codebase uses both patterns: ExecView/LogsPanel/YamlEditor use wildcard,
// but concrete handlers are clearer for simple cases with few keys.
const layerId = `file-browser-view-${Date.now()}`

function handleEscape(_event: KeyboardEvent, context: HandlerContext): boolean {
  if (context.isInputFocused) return false
  goBack()
  return true
}

function handleBackspace(_event: KeyboardEvent, context: HandlerContext): boolean {
  if (context.isInputFocused) return false
  // If at root, let global.back handle router.back()
  if (store.currentPath === '/') {
    return false
  }
  store.navigateUp().catch(console.error) // Fire-and-forget with error logging
  return true
}

onMounted(async () => {
  // Register keyboard layer
  manager.registerLayer({
    id: layerId,
    priority: 20,
    handlers: new Map([
      ['Escape', handleEscape],
      ['Backspace', handleBackspace],
    ]),
    enabled: true,
  })

  // Validate container param exists
  if (!container.value) {
    console.error('FileBrowserView: No container specified')
    router.replace({ name: 'resource-detail', params: route.params, query: { ns: namespace.value } })
    return
  }

  // Fetch containers for container switcher
  try {
    const response = await client.getManifest?.({
      clusterId: clusterId.value,
      namespace: namespace.value ?? '',
      name: podName.value,
      resourceType: 'pods',
      format: 'json',
    })
    // manifest is returned as JSON string, parse it
    const manifest = response?.manifest ? JSON.parse(response.manifest) : null
    containers.value = manifest?.spec?.containers?.map((c: { name: string }) => c.name) ?? []
  } catch (err) {
    console.error('FileBrowserView: Failed to fetch containers', err)
    // Continue with single container from query param
    containers.value = [container.value]
  }
})

onUnmounted(() => {
  manager.unregisterLayer(layerId)
  store.reset()
})

function goBack() {
  router.back()
}

function handleContainerChange(newContainer: string) {
  // Update URL - the new target remounts this view (AppLayout key)
  router.replace({
    ...route,
    query: { ...route.query, container: newContainer }
  })
}
</script>

<template>
  <div class="file-browser-view h-full flex flex-col bg-background">
    <!-- Header -->
    <header class="detail-header flex items-center gap-3 px-4 py-2 border-b border-border">
      <Button variant="ghost" size="sm" @click="goBack">
        <ArrowLeft class="h-4 w-4 mr-1" />
        Back
        <kbd class="ml-2 text-xs text-muted-foreground">Esc</kbd>
      </Button>

      <div class="flex items-center gap-2 text-sm text-muted-foreground">
        <span>pods</span>
        <span>/</span>
        <span>{{ namespace }}</span>
        <span>/</span>
        <span class="text-foreground">{{ podName }}</span>
      </div>

      <div class="flex items-center gap-2 ml-auto">
        <FolderOpen class="h-4 w-4 text-muted-foreground" />
        <span class="text-sm font-medium">Files</span>
      </div>
    </header>

    <!-- File Browser (only render if valid container) -->
    <FileBrowser
      v-if="isValidContainer"
      class="flex-1"
      :cluster-id="clusterId"
      :namespace="namespace ?? ''"
      :pod-name="podName"
      :container="container"
      :containers="containers"
      @container-change="handleContainerChange"
    />
    <!-- NOTE: Defensive fallback - normally redirect happens synchronously in setup,
         but router.replace may be async in edge cases (guards, etc.) -->
    <div v-else class="flex-1 flex items-center justify-center text-muted-foreground">
      Redirecting...
    </div>
  </div>
</template>

<style scoped>
.detail-header {
  background: var(--card);
}
</style>
