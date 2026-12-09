/**
 * SettingsPage - Application settings
 *
 * Includes:
 * - Connection: gRPC server URL (web mode only)
 * - Kubeconfig: kubeconfig files selection, KubeconfigSection (desktop mode only)
 * - Chart Sources: the user's Helm repositories and the app's own (desktop mode only)
 * - Label Columns: configure visible label columns
 * - Apply Settings: SSA field manager override (desktop: editable, web: read-only server value)
 * - Downloads: BlobSink max file size (web mode only)
 * - About: version, What's new (desktop mode only; ?section=whats-new opens it), licenses
 * - An installed extension's sections (extensions/types.ts settingsSections)
 */
<script setup lang="ts">
import { ref, computed, nextTick, onMounted, watch } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useSettingsStore } from '@/stores/settingsStore'
import { isDesktopMode } from '@/composables/usePlatform'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { Server, RefreshCw, FolderOpen, Download, ChevronRight, Tags, Wrench, Info, Package } from 'lucide-vue-next'
import { BackButton } from '@/components/ui/back-button'
import { Collapsible, CollapsibleTrigger, CollapsibleContent } from '@/components/ui/collapsible'
import LabelColumnsSection from './LabelColumnsSection.vue'
import AboutSection from './AboutSection.vue'
import HelmSourcesSection from './HelmSourcesSection.vue'
import KubeconfigSection from './KubeconfigSection.vue'
import { extension } from '@/extensions/registry'
import { FIELD_MANAGER_KEY } from '@/services/adapters/adapter-utils'
import { runtimeConfig } from '@/services/runtimeConfig'

const router = useRouter()
const settingsStore = useSettingsStore()
const extraSections = extension().settingsSections ?? []

// ?section=whats-new (What's new's "All releases", the sidebar version):
// About opens and scrolls to its What's new.
const route = useRoute()
const aboutOpen = ref(false)
watch(() => route.query.section, async (section) => {
  if (section !== 'whats-new') return
  aboutOpen.value = true
  await nextTick()
  document.getElementById('whats-new')?.scrollIntoView({ block: 'start' })
}, { immediate: true })

function goBack() {
  router.back()
}

// Local state for editing
const localUrl = ref('')

// Platform detection -- use single source of truth instead of inline !('go' in window)
const isWeb = computed(() => !isDesktopMode())

// Debug logging directory (desktop debug builds only)
const logDir = ref<string>('')

onMounted(async () => {
  // Initialize with current effective URL (web mode)
  localUrl.value = settingsStore.getEffectiveGrpcUrl()

  // Load log directory (desktop mode only, debug builds)
  if (!isWeb.value) {
    try {
      const { GetLogDir } = await import('../../../wailsjs/go/backend/ScoutBackend')
      logDir.value = await GetLogDir()
    } catch {
      // Not a debug build or binding unavailable
    }
  }
})

async function revealLogDir(): Promise<void> {
  if (!logDir.value) return
  try {
    const { RevealInFinder } = await import('../../../wailsjs/go/backend/ScoutBackend')
    await RevealInFinder(logDir.value)
  } catch (e) {
    console.error('[SettingsPage] Failed to reveal log dir:', e)
  }
}

// Check if URL changed (existing)
const isDirty = computed(() => {
  const effective = settingsStore.getEffectiveGrpcUrl()
  return localUrl.value !== effective
})

// Local MB value for editing (settingsStore stores bytes internally)
const localMaxDownloadMB = ref(Math.round(settingsStore.maxDownloadSize / (1024 * 1024)))
const isDirtyDownload = computed(() => {
  return localMaxDownloadMB.value !== Math.round(settingsStore.maxDownloadSize / (1024 * 1024))
})

function saveDownloadSettings(): void {
  const bytes = localMaxDownloadMB.value * 1024 * 1024
  settingsStore.setMaxDownloadSize(bytes)
}

/**
 * Save settings and reload page to apply new connection
 */
function saveAndReconnect(): void {
  settingsStore.setGrpcUrl(localUrl.value)
  window.location.reload()
}

// === Apply Settings section state (desktop only) ===
const localFieldManager = ref(localStorage.getItem(FIELD_MANAGER_KEY) ?? '')
// Track the last-saved value in a ref so computed isDirtyFieldManager stays reactive.
// localStorage is NOT reactive -- Vue cannot track reads from it.
const savedFieldManager = ref(localStorage.getItem(FIELD_MANAGER_KEY) ?? '')

function saveFieldManager(): void {
  const value = localFieldManager.value.trim()
  if (value) {
    localStorage.setItem(FIELD_MANAGER_KEY, value)
  } else {
    localStorage.removeItem(FIELD_MANAGER_KEY)
  }
  // Sync input to trimmed value so isDirtyFieldManager correctly becomes false
  localFieldManager.value = value
  savedFieldManager.value = value
}

function resetFieldManager(): void {
  localFieldManager.value = ''
  localStorage.removeItem(FIELD_MANAGER_KEY)
  savedFieldManager.value = ''
}

const isDirtyFieldManager = computed(() => {
  return localFieldManager.value !== savedFieldManager.value
})

const serverFieldManager = computed(() =>
  runtimeConfig.get('SCOUT_FIELD_MANAGER') ?? ''
)

</script>

<template>
  <div class="flex h-full flex-col">
    <!-- Header -->
    <div class="border-b bg-background px-6 py-4 flex items-center gap-4">
      <BackButton @click="goBack" />
      <h1 class="text-xl font-semibold">Settings</h1>
    </div>

    <!-- Content -->
    <div class="flex-1 overflow-auto p-6">
      <div class="mx-auto max-w-2xl space-y-6">
        <!-- Connection Settings (web mode only) -->
        <Collapsible v-if="isWeb" class="group/collapsible overflow-hidden rounded-lg border bg-card">
          <CollapsibleTrigger class="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-muted/50">
            <Server class="size-5 text-muted-foreground" />
            <div class="flex-1 min-w-0">
              <h2 class="font-medium">Connection</h2>
              <p class="text-sm text-muted-foreground">
                Configure the Scout gRPC server connection
              </p>
            </div>
            <ChevronRight class="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
          </CollapsibleTrigger>
          <CollapsibleContent>
          <div class="border-t space-y-4 p-4">
            <div class="space-y-2">
              <label for="grpc-url" class="text-sm font-medium">
                Server URL
              </label>
              <Input
                id="grpc-url"
                v-model="localUrl"
                placeholder="https://vorp.example.com (default: current origin)"
                class="font-mono"
              />
              <p class="text-xs text-muted-foreground">
                The gRPC-Web endpoint (Envoy proxy address)
              </p>
            </div>

            <div class="flex items-center gap-2">
              <Button
                :disabled="!isDirty"
                @click="saveAndReconnect"
              >
                <RefreshCw class="mr-2 size-4" />
                Save & Reconnect
              </Button>
              <span v-if="isDirty" class="text-sm text-muted-foreground">
                Unsaved changes
              </span>
            </div>
          </div>
          </CollapsibleContent>
        </Collapsible>

        <!-- Downloads section (web mode only -- BlobSink fallback size limit) -->
        <Collapsible v-if="isWeb" class="group/collapsible overflow-hidden rounded-lg border bg-card">
          <CollapsibleTrigger class="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-muted/50">
            <Download class="size-5 text-muted-foreground" />
            <div class="flex-1 min-w-0">
              <h2 class="font-medium">Downloads</h2>
              <p class="text-sm text-muted-foreground">
                Configure file download behavior
              </p>
            </div>
            <ChevronRight class="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
          </CollapsibleTrigger>
          <CollapsibleContent>
          <div class="border-t space-y-4 p-4">
            <div class="space-y-2">
              <label for="max-download-size" class="text-sm font-medium">
                Maximum file size (MB)
              </label>
              <div class="flex items-center gap-2">
                <Input
                  id="max-download-size"
                  v-model.number="localMaxDownloadMB"
                  type="number"
                  min="10"
                  max="2048"
                  class="w-28 font-mono"
                />
                <span class="text-sm text-muted-foreground">MB</span>
              </div>
              <p class="text-xs text-muted-foreground">
                Limit for downloads in Safari and private browsing mode.
                Chrome, Firefox, and Edge stream directly to disk with no size limit.
              </p>
            </div>

            <Button
              :disabled="!isDirtyDownload"
              variant="outline"
              @click="saveDownloadSettings"
            >
              Save
            </Button>
          </div>
          </CollapsibleContent>
        </Collapsible>

        <!-- Sections an extension adds (e.g. kubectl access through a hub); each renders nothing where it does not apply -->
        <component :is="section" v-for="(section, index) in extraSections" :key="index" />

        <!-- Label Columns -->
        <Collapsible class="group/collapsible overflow-hidden rounded-lg border bg-card">
          <CollapsibleTrigger class="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-muted/50">
            <Tags class="size-5 text-muted-foreground" />
            <div class="flex-1 min-w-0">
              <h2 class="font-medium">Label Columns</h2>
              <p class="text-sm text-muted-foreground">
                Show Kubernetes label values as table columns
              </p>
            </div>
            <ChevronRight class="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
          </CollapsibleTrigger>
          <CollapsibleContent>
            <div class="border-t space-y-4 p-4">
              <LabelColumnsSection />
            </div>
          </CollapsibleContent>
        </Collapsible>

        <!-- Apply Settings (desktop: editable override, web: read-only server value) -->
        <Collapsible class="group/collapsible overflow-hidden rounded-lg border bg-card">
          <CollapsibleTrigger class="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-muted/50">
            <Wrench class="size-5 text-muted-foreground" />
            <div class="flex-1 min-w-0">
              <h2 class="font-medium">Apply Settings</h2>
              <p class="text-sm text-muted-foreground">
                Configure Server-Side Apply behavior
              </p>
            </div>
            <ChevronRight class="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
          </CollapsibleTrigger>
          <CollapsibleContent>
            <div class="border-t space-y-4 p-4">
              <!-- Desktop mode: editable input (unchanged) -->
              <template v-if="!isWeb">
                <div class="space-y-2">
                  <label for="field-manager" class="flex items-center gap-2 text-sm font-medium">
                    <Wrench class="size-4 text-muted-foreground" />
                    Field Manager Name
                  </label>
                  <p class="text-xs text-muted-foreground">
                    SSA identity used when applying manifests. Empty = Scout default.
                  </p>
                  <Input
                    id="field-manager"
                    v-model="localFieldManager"
                    placeholder="kubectl-client-side-apply (default)"
                    class="font-mono"
                  />
                </div>
                <div class="flex items-center gap-2">
                  <Button
                    :disabled="!isDirtyFieldManager"
                    variant="outline"
                    @click="saveFieldManager"
                  >
                    Save
                  </Button>
                  <Button
                    variant="ghost"
                    :disabled="!localFieldManager"
                    @click="resetFieldManager"
                  >
                    Reset to default
                  </Button>
                </div>
              </template>

              <!-- Web mode: read-only display of server config -->
              <template v-else>
                <div class="space-y-2">
                  <label class="flex items-center gap-2 text-sm font-medium">
                    <Wrench class="size-4 text-muted-foreground" />
                    Field Manager Name
                  </label>
                  <p class="text-xs text-muted-foreground">
                    Configured on the server via SCOUT_FIELD_MANAGER environment variable.
                  </p>
                  <div class="rounded-xs border bg-muted/50 px-3 py-2 font-mono text-sm">
                    {{ serverFieldManager || 'Not configured' }}
                  </div>
                </div>
              </template>
            </div>
          </CollapsibleContent>
        </Collapsible>

        <!-- Kubeconfig section (desktop only, replaces old "Desktop mode notice") -->
        <Collapsible v-if="!isWeb" class="group/collapsible overflow-hidden rounded-lg border bg-card">
          <CollapsibleTrigger class="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-muted/50">
            <FolderOpen class="size-5 text-muted-foreground" />
            <div class="flex-1 min-w-0">
              <h2 class="font-medium">Kubeconfig</h2>
              <p class="text-sm text-muted-foreground">
                Select kubeconfig files for Kubernetes access
              </p>
            </div>
            <ChevronRight class="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
          </CollapsibleTrigger>
          <CollapsibleContent>
            <div class="border-t p-4">
              <KubeconfigSection />
            </div>
          </CollapsibleContent>
        </Collapsible>

        <!-- Chart sources for the Helm releases pages (desktop only; a server's come from its chart) -->
        <Collapsible v-if="!isWeb" class="group/collapsible overflow-hidden rounded-lg border bg-card">
          <CollapsibleTrigger class="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-muted/50">
            <Package class="size-5 text-muted-foreground" />
            <div class="flex-1 min-w-0">
              <h2 class="font-medium">Chart Sources</h2>
              <p class="text-sm text-muted-foreground">
                Repositories and registries for Helm chart updates
              </p>
            </div>
            <ChevronRight class="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
          </CollapsibleTrigger>
          <CollapsibleContent>
            <div class="border-t p-4">
              <HelmSourcesSection />
            </div>
          </CollapsibleContent>
        </Collapsible>

        <!-- Debug log directory (visible only in debug builds) -->
        <div v-if="logDir" class="flex items-center gap-2 rounded-lg border bg-card px-4 py-3">
          <span class="text-sm text-muted-foreground">Log files:</span>
          <span class="min-w-0 flex-1 truncate text-sm font-mono">{{ logDir }}</span>
          <Button variant="ghost" size="sm" @click="revealLogDir">
            Open
          </Button>
        </div>

        <!--
          About — version and third-party notices. Never hidden behind a licensing
          guard: the notices discharge the open-source licence obligations.
        -->
        <Collapsible v-model:open="aboutOpen" class="group/collapsible overflow-hidden rounded-lg border bg-card">
          <CollapsibleTrigger class="flex w-full items-center gap-2 px-4 py-3 text-left hover:bg-muted/50">
            <Info class="size-5 text-muted-foreground" />
            <div class="flex-1 min-w-0">
              <h2 class="font-medium">About</h2>
              <p class="text-sm text-muted-foreground">
                {{ isWeb ? 'Version and open-source licenses' : 'Version, what\'s new and open-source licenses' }}
              </p>
            </div>
            <ChevronRight class="size-4 shrink-0 text-muted-foreground transition-transform duration-200 group-data-[state=open]/collapsible:rotate-90" />
          </CollapsibleTrigger>
          <CollapsibleContent>
            <div class="border-t space-y-4 p-4">
              <AboutSection />
            </div>
          </CollapsibleContent>
        </Collapsible>

      </div>
    </div>
  </div>
</template>
