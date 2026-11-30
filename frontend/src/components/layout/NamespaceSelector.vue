<script setup lang="ts">
/**
 * NamespaceSelector - Searchable namespace dropdown using Command + Popover
 *
 * Features:
 * - "All namespaces" option at top
 * - Searchable list of namespaces
 * - Updates URL query param on selection
 * - Syncs with contextStore
 * - Gets namespaces from contextStore (via subscription)
 * - Uses SidebarMenuButton for consistent collapsed behavior
 *
 * Desktop, a user with permissions in only some namespaces: the list is
 * the namespaces they may read — the kubeconfig context's plus the ones they
 * add here ("Add namespace"); "All" means all of those. Added namespaces they
 * cannot work in are listed apart with the reason, and can be removed.
 * "Refresh access" asks Scout to re-check now. A user who may list namespaces
 * but read only some sees the full list with the unreadable ones marked.
 */
import { ref, computed, watch } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { Check, ChevronsUpDown, Layers, Loader2, Globe, RefreshCw, Lock, Plus, X, ShieldCheck } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Popover, PopoverContent, PopoverTrigger } from '@/components/ui/popover'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
  CommandSeparator,
} from '@/components/ui/command'
import {
  SidebarMenu,
  SidebarMenuItem,
  SidebarMenuButton,
  useSidebar,
} from '@/components/ui/sidebar'
import { useContextStore } from '@/stores/contextStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useRouteContext } from '@/composables/useRouteContext'
import { useNamespaceScope } from '@/composables/useNamespaceScope'
import { useHubAdmin } from '@/composables/useHubAdmin'
import { isDesktopMode } from '@/composables/usePlatform'
import { extension } from '@/extensions/registry'
import ScopeLimitHint from '@/components/ScopeLimitHint.vue'
import type { NamespaceAccessState } from '@/services/adapters/types'
import { storeToRefs } from 'pinia'

const props = defineProps<{
  /** Disable when no cluster selected */
  disabled?: boolean
}>()

const route = useRoute()
const router = useRouter()
const { resourceType } = useRouteContext()
const contextStore = useContextStore()
const discoveryStore = useDiscoveryStore()
const { namespace, namespaceLabel, namespaces, namespacesLoaded, namespacesError, cluster } = storeToRefs(contextStore)
const { reconnectNamespaces } = contextStore
const { isReady: discoveryReady, currentClusterId } = storeToRefs(discoveryStore)
const { isMobile } = useSidebar()

// Popover open state
const open = ref(false)

// The user's namespace scope (Desktop; Server direct clusters)
const scopeView = useNamespaceScope(open)
const {
  limited, scoped, hintsEnabled, loading: scopeLoading, error: scopeError, problem: scopeProblem, hints, unavailableHints,
} = scopeView
watch(open, (isOpen) => {
  if (isOpen) scopeView.onOpen()
})
// A scope cut at the hub's candidate limit says so to everybody; an
// admin is told which limit, everybody else to ask an admin — except on
// Desktop, which has none.
const isHubAdmin = useHubAdmin()
const isDesktop = isDesktopMode()
// Where an admin sees the hub's settings, if the extension says (extensions/types.ts).
const settingsLabel = extension().hubSettingsLink?.label
const candidatesLimitShown = computed(() => scoped.value && scopeView.scope.value?.truncated === true)

// Loading state: disabled or not loaded yet (but not if error — error stops spinner)
const isLoading = computed(() => !props.disabled && !namespacesLoaded.value)
const hasPermissionError = computed(() => !!namespacesError.value)

// Cluster-scoped resources don't have namespace filtering
// resourceType from useRouteContext handles both meta and params
const isClusterScoped = computed(() => {
  if (!resourceType.value) return false
  // Wait for discovery to load for current cluster before determining scope
  if (!cluster.value || !discoveryReady.value || currentClusterId.value !== cluster.value) return false
  return !discoveryStore.isNamespaced(resourceType.value)
})

const allLabel = computed(() => (limited.value ? 'All accessible namespaces' : 'All namespaces'))

// Display label for button
const displayLabel = computed(() => {
  if (isClusterScoped.value) return 'Cluster-scoped'
  if (namespace.value === null) return allLabel.value
  return namespaceLabel.value
})

const countLabel = computed(() =>
  limited.value ? `${namespaces.value.length} accessible` : `${namespaces.value.length} namespace(s)`,
)

function stateLabel(state: NamespaceAccessState): string {
  switch (state) {
    case 'NO_ACCESS':
      return 'no access'
    case 'NOT_FOUND':
      return 'not found'
    case 'UNKNOWN':
      return 'not checked'
    default:
      return ''
  }
}

/** A listed namespace the user cannot work in (the full list of a user who may list namespaces). */
function noAccess(ns: string): boolean {
  return scopeView.noAccess(ns)
}

function fromKubeconfig(ns: string): boolean {
  return scopeView.accessOf(ns)?.fromContext === true
}

// "Add namespace" form
const newNamespace = ref('')
const addError = ref<string | null>(null)
const adding = ref(false)

async function submitNamespace(): Promise<void> {
  if (adding.value || newNamespace.value.trim() === '') return
  adding.value = true
  try {
    addError.value = await scopeView.addHint(newNamespace.value)
    if (!addError.value) newNamespace.value = ''
  } finally {
    adding.value = false
  }
}

async function removeNamespace(name: string): Promise<void> {
  if (namespace.value === name) selectNamespace(null)
  await scopeView.removeHint(name)
}

/**
 * Select a namespace and update URL.
 * Clears drilldown-related params when switching namespace,
 * as the drilldown filter belongs to the previous namespace context.
 */
function selectNamespace(ns: string | null): void {
  open.value = false
  contextStore.setNamespace(ns)

  const hasDrilldown = !!route.query.drilldownFrom
  const query = hasDrilldown
    ? {
        ...route.query,
        ns: ns || undefined,
        drilldownFrom: undefined,
        labelSelector: undefined,
        fieldSelector: undefined,
      }
    : {
        ...route.query,
        ns: ns || undefined,
      }

  router.push({ path: route.path, query })
}
</script>

<template>
  <SidebarMenu>
    <SidebarMenuItem>
      <Popover v-model:open="open">
        <PopoverTrigger as-child>
          <SidebarMenuButton
            size="lg"
            :disabled="disabled || isClusterScoped"
            :tooltip="displayLabel"
            class="data-[state=open]:bg-sidebar-accent data-[state=open]:text-sidebar-accent-foreground"
          >
            <div
              class="flex aspect-square size-8 items-center justify-center rounded-lg"
              :class="[
                isClusterScoped
                  ? 'bg-muted text-muted-foreground'
                  : 'bg-sidebar-primary text-sidebar-primary-foreground'
              ]"
            >
              <Lock v-if="hasPermissionError" class="size-4 text-status-error" />
              <Loader2 v-else-if="isLoading" class="size-4 animate-spin" />
              <Globe v-else-if="isClusterScoped" class="size-4" />
              <Layers v-else class="size-4" />
            </div>
            <div class="grid flex-1 text-left text-sm leading-tight">
              <span
                class="truncate font-semibold"
                :class="namespace && !isClusterScoped && 'text-namespace-active'"
              >{{ displayLabel }}</span>
              <span class="truncate text-xs text-muted-foreground">
                {{ countLabel }}
              </span>
            </div>
            <ChevronsUpDown v-if="!isClusterScoped" class="ml-auto" />
          </SidebarMenuButton>
        </PopoverTrigger>
        <PopoverContent
          class="w-[--reka-popover-trigger-width] min-w-56 p-0"
          :side="isMobile ? 'bottom' : 'right'"
          align="start"
        >
          <!-- The current value opens highlighted and scrolled into view
               (ListboxRoot highlights the item matching its modelValue). -->
          <Command :model-value="namespace ?? '__all__'">
            <CommandInput placeholder="Search namespaces..." />
            <CommandList>
              <CommandEmpty>No namespace found.</CommandEmpty>

              <!-- All namespaces option -->
              <CommandGroup>
                <CommandItem
                  value="__all__"
                  class="gap-2"
                  @select="selectNamespace(null)"
                >
                  <Check
                    class="size-4"
                    :class="namespace === null ? 'opacity-100' : 'opacity-0'"
                  />
                  <span class="font-medium">{{ allLabel }}</span>
                  <kbd class="ml-auto text-xs text-muted-foreground bg-muted px-1.5 py-0.5 rounded font-mono">0</kbd>
                </CommandItem>
              </CommandGroup>

              <CommandSeparator v-if="namespaces.length > 0" />

              <!-- Namespace list -->
              <CommandGroup v-if="namespaces.length > 0" heading="Namespaces">
                <CommandItem
                  v-for="ns in namespaces"
                  :key="ns"
                  :value="ns"
                  class="gap-2"
                  @select="selectNamespace(ns)"
                >
                  <Check
                    class="size-4"
                    :class="namespace === ns ? 'opacity-100' : 'opacity-0'"
                  />
                  <span class="truncate" :class="noAccess(ns) && 'text-muted-foreground'">{{ ns }}</span>
                  <span v-if="fromKubeconfig(ns)" class="ml-auto text-[10px] text-muted-foreground" title="Namespace of the kubeconfig context">kubeconfig</span>
                  <Lock v-else-if="noAccess(ns)" class="ml-auto size-3 text-muted-foreground" aria-label="No access" />
                </CommandItem>
              </CommandGroup>

              <!-- Added namespaces the user cannot work in (Desktop) -->
              <template v-if="limited && hintsEnabled && unavailableHints.length > 0">
                <CommandSeparator />
                <CommandGroup heading="Not accessible">
                  <CommandItem
                    v-for="item in unavailableHints"
                    :key="`na-${item.name}`"
                    :value="`na-${item.name}`"
                    disabled
                    class="gap-2"
                  >
                    <Lock class="size-4 text-muted-foreground" />
                    <span class="truncate text-muted-foreground">{{ item.name }}</span>
                    <span class="ml-auto text-[10px] text-muted-foreground">{{ stateLabel(item.state) }}</span>
                  </CommandItem>
                </CommandGroup>
              </template>
            </CommandList>
          </Command>

          <!-- The namespaces the user works in (Desktop, limited permissions; Server finds them itself) -->
          <div v-if="limited && hintsEnabled" class="border-t px-2 py-2 space-y-1.5" data-testid="namespace-scope-editor">
            <form class="flex items-center gap-1" @submit.prevent="submitNamespace">
              <Input
                v-model="newNamespace"
                placeholder="Add namespace..."
                class="h-7 text-xs"
                aria-label="Add namespace"
                :disabled="adding"
                @input="addError = null"
              />
              <Button type="submit" variant="ghost" size="icon" class="size-7 shrink-0" title="Add namespace" :disabled="adding">
                <Loader2 v-if="adding" class="size-3 animate-spin" />
                <Plus v-else class="size-3" />
              </Button>
            </form>
            <p v-if="addError" class="text-[11px] text-status-error">{{ addError }}</p>
            <div v-if="hints.length > 0" class="flex flex-wrap gap-1">
              <span
                v-for="name in hints"
                :key="`hint-${name}`"
                class="inline-flex items-center gap-0.5 rounded bg-muted px-1.5 py-0.5 text-[11px]"
              >
                {{ name }}
                <button
                  type="button"
                  class="text-muted-foreground hover:text-foreground"
                  :aria-label="`Remove ${name}`"
                  @click="removeNamespace(name)"
                >
                  <X class="size-3" />
                </button>
              </span>
            </div>
          </div>

          <!-- Why the scope could not be read or built -->
          <div
            v-if="scoped && (scopeProblem || scopeError)"
            class="border-t px-2 py-1.5 space-y-1"
            data-testid="namespace-scope-status"
          >
            <p v-if="scopeProblem" class="text-[11px] text-status-warning">{{ scopeProblem }}</p>
            <p v-if="scopeError" class="text-[11px] text-status-error">{{ scopeError }}</p>
          </div>

          <!-- The hub stopped checking candidates at its limit -->
          <div
            v-if="candidatesLimitShown"
            class="border-t px-2 py-1.5 flex items-center gap-1.5 text-[11px] text-status-warning"
            data-testid="namespace-scope-candidates-limit"
          >
            <span v-if="isHubAdmin">More namespaces than SCOUT_ACCESS_SCOPE_MAX_CANDIDATES<template v-if="settingsLabel"> — {{ settingsLabel }}</template></span>
            <span v-else-if="isDesktop">Some namespaces you can read may be missing.</span>
            <span v-else>Some namespaces you can read may be missing. Ask your VorPilot admin.</span>
            <ScopeLimitHint kind="candidates" :admin="isHubAdmin" />
          </div>

          <div class="border-t px-2 py-1.5 flex items-center justify-between">
            <span class="text-xs text-muted-foreground">
              <template v-if="hasPermissionError">
                <span class="text-status-error">Access denied</span>
              </template>
              <template v-else-if="isLoading">Loading...</template>
              <template v-else>{{ countLabel }}</template>
            </span>
            <div class="flex items-center">
              <Button
                v-if="scoped"
                variant="ghost"
                size="icon"
                class="size-6"
                title="Refresh access"
                :disabled="scopeLoading"
                @click.stop="scopeView.refresh()"
              >
                <Loader2 v-if="scopeLoading" class="size-3 animate-spin" />
                <ShieldCheck v-else class="size-3" />
              </Button>
              <Button
                variant="ghost"
                size="icon"
                class="size-6"
                title="Reconnect"
                @click.stop="reconnectNamespaces"
              >
                <RefreshCw class="size-3" />
              </Button>
            </div>
          </div>
        </PopoverContent>
      </Popover>
    </SidebarMenuItem>
  </SidebarMenu>
</template>
