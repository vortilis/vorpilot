/**
 * CommandPaletteHeader - Top header with command/filter input
 *
 * Structure:
 * [SidebarTrigger] | [:] [Filter/Command input...]        [Recent ▾]
 *                       [Suggestions dropdown]
 *
 * Features:
 * - Command mode (`:`) - Navigate to resources, switch namespace
 * - Filter mode (`/`) - Filter current view with debounced store sync
 * - Autocomplete suggestions for commands
 * - Mode indicator shows current mode
 * - Recent views dropdown (up to 20 items) for quick navigation
 *
 * Keyboard:
 * - `:` - Activate command mode (global)
 * - `/` - Activate filter mode (global)
 * - Escape - Deactivate and return focus
 * - Enter - Execute command / apply filter
 * - Tab - Accept autocomplete
 * - Up/Down - Navigate suggestions
 */
<script setup lang="ts">
import { ref, watch, computed, nextTick, onUnmounted } from 'vue'
import { useRouter, useRoute } from 'vue-router'
import { watchDebounced, useElementBounding } from '@vueuse/core'
import { Search, X, ChevronDown, Command as CommandIcon, Filter, Box, Folder, Server, HelpCircle, Pin } from 'lucide-vue-next'
import {
  Command,
  CommandInput,
  CommandList,
  CommandGroup,
  CommandItem,
} from '@/components/ui/command'
import { SidebarTrigger } from '@/components/ui/sidebar'
import { Tooltip, TooltipTrigger, TooltipContent } from '@/components/ui/tooltip'
import { Separator } from '@/components/ui/separator'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { useTimeout } from '@/composables/useTimeout'
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuTrigger,
} from '@/components/ui/dropdown-menu'
import { useFilterStore } from '@/stores/filterStore'
import { useRecentViewsStore } from '@/stores/recentViewsStore'
import { useCommandInputStore } from '@/stores/commandInputStore'
import { useClustersStore } from '@/stores/clustersStore'
import { useContextStore, buildClusterPath } from '@/stores/contextStore'
import { useDiscoveryStore } from '@/stores/discoveryStore'
import { useAliasStore } from '@/stores/aliasStore'
import { useNavigation } from '@/composables/useNavigation'
import {
  parseCommand,
  getCommandSuggestions,
  type CommandSuggestion,
  type DynamicResource,
} from '@/services/commandParser'
import { getLatinChar, isPrintableKey } from '@/lib/layoutDetection'
import { findTypedCluster, switchableContextOptions, switchesWithoutProbe } from '@/lib/clusterDisplay'
import { useKeyboardManager } from '@/composables/keyboard/useKeyboardManager'
import type { HandlerContext } from '@/composables/keyboard/types'
import DensitySelector from './DensitySelector.vue'
import FilterSyntaxHelp from './FilterSyntaxHelp.vue'
import RecentViewItem from '@/components/layout/RecentViewItem.vue'
import { storeToRefs } from 'pinia'
import { usePinAction } from '@/composables/usePinAction'

const router = useRouter()
const route = useRoute()

// Check if we're on a detail page (has :name param)
const isDetailPage = computed(() => !!route.params.name)

// Stores
const filterStore = useFilterStore()
const recentViewsStore = useRecentViewsStore()
const commandInputStore = useCommandInputStore()
const clustersStore = useClustersStore()
const contextStore = useContextStore()
const discoveryStore = useDiscoveryStore()
const aliasStore = useAliasStore()
const { allItems: navItems } = useNavigation()
const keyboardManager = useKeyboardManager()

const { isActive: isFilterActive } = storeToRefs(filterStore)
const { views: recentViews } = storeToRefs(recentViewsStore)
const { clusters } = storeToRefs(clustersStore)
const { namespaces } = storeToRefs(contextStore)

// Pin action composable (replaces inline pin logic)
const {
  isPinnable,
  isCurrentViewPinned: isActivePinned,
  isPinDisabled,
  pinType,
  pinTooltip,
  togglePin: handlePinClick,
} = usePinAction()

// CommandPaletteHeader only shows pin on LIST views (detail/topology have own buttons)
const showPinButton = computed(() => isPinnable.value && pinType.value === 'list')
const {
  isActive: isInputActive,
  isCommandMode,
  isFilterMode,
  text: commandText,
} = storeToRefs(commandInputStore)

// Input ref for focus management
const inputRef = ref<InstanceType<typeof Input> | null>(null)

// Command component ref (for accessing filterState in command mode)
const commandRef = ref<InstanceType<typeof Command> | null>(null)

// Container ref for dropdown positioning (used with Teleport)
const inputContainerRef = ref<HTMLElement | null>(null)
const inputBounding = useElementBounding(inputContainerRef)

// Selected value for Command v-model (used by Tab to accept suggestion)
const selectedValue = ref<string>('')

// Local filter text for instant UI response (when not in command mode).
// Init from filterStore: on fresh page load afterEach sets filterStore.text
// before CPH mounts, so ref('') would miss the value (watcher has no immediate).
const localFilterText = ref(filterStore.text)

// Mode selector dropdown state
const showModeSelector = ref(false)
const selectedModeValue = ref<string>('')  // for Command v-model
const modeSelectorRef = ref<HTMLElement | null>(null)
const modeSelectorIndex = ref(0)  // 0 = filter, 1 = command

// Dropdown position style (computed from input bounding)
const dropdownStyle = computed(() => ({
  position: 'fixed' as const,
  top: `${inputBounding.bottom.value + 4}px`,
  left: `${inputBounding.left.value}px`,
  width: `${inputBounding.width.value}px`,
  zIndex: 9999,
}))

// Safe timeout with auto-cleanup on unmount
const blurTimeout = useTimeout()

// Writable computed for v-model binding
// Reads from command text or local filter text based on mode
// Writes to appropriate store/ref
const inputValue = computed({
  get: () => isInputActive.value ? commandText.value : localFilterText.value,
  set: (value: string) => {
    if (isInputActive.value) {
      commandInputStore.setText(value)
    } else {
      localFilterText.value = value
    }
  },
})

// Placeholder text based on mode
const placeholderText = computed(() => {
  if (isCommandMode.value) return 'Type command... (pod, deploy, ns default)'
  if (isFilterMode.value) return 'Filter...'
  return 'Filter...'
})

// Is input enabled (either command mode or filter active)
const isInputEnabled = computed(() => isInputActive.value || isFilterActive.value)

// Switchable clusters for autocomplete: HEALTHY, UNVERIFIED (probed on pick) and
// remote clusters (shown by display name, executed by context).
const switchableClusters = computed(() => switchableContextOptions(clusters.value))

// Dynamic resources from Discovery API for autocomplete
const dynamicResources = computed<DynamicResource[]>(() =>
  navItems.value.map(item => ({
    key: item.key,
    name: item.name,
    group: item.group,
    label: item.label,
  }))
)

// Search text for command mode (from Command's filterState or store)
const commandSearchText = computed(() => {
  if (!isCommandMode.value) return ''
  // Use Command's filterState when available, fallback to store
  return commandRef.value?.filterState.search ?? commandText.value
})

// Autocomplete suggestions for command mode
const suggestions = computed<CommandSuggestion[]>(() => {
  if (!isCommandMode.value) return []
  return getCommandSuggestions(commandSearchText.value, {
    namespaces: namespaces.value,
    clusters: switchableClusters.value,
    resources: dynamicResources.value,
    aliasMap: aliasStore.mergedAliases,
  })
})

// Focus input when mode activated
watch(isInputActive, async (active) => {
  if (active) {
    // Check if we should skip selection (auto-activation via typing)
    const skipSelect = commandInputStore.consumeSkipSelect()

    await nextTick()

    // When entering filter mode, restore existing filter text
    if (isFilterMode.value && localFilterText.value) {
      commandInputStore.setText(localFilterText.value)
      await nextTick()
    }

    // Input component may wrap the actual input element
    const el = inputRef.value?.$el?.querySelector('input') ?? inputRef.value?.$el
    el?.focus()

    // Select all text so user can easily replace or keep it
    // Skip if auto-activated via typing (user already typed first char)
    if (el instanceof HTMLInputElement && !skipSelect) {
      el.select()
    }
  }
})

// Focus mode selector when opened for keyboard navigation
// Also registers a blocking keyboard layer to prevent global hotkeys while dropdown is visible
watch(showModeSelector, async (show) => {
  if (show) {
    // Block all keyboard shortcuts while mode selector is open
    keyboardManager.registerLayer({
      id: 'mode-selector',
      priority: 60,
      enabled: true,
      handlers: new Map([
        ['*', (_event: KeyboardEvent, _ctx: HandlerContext) => {
          // Let navigation keys through to mode selector's Vue handlers
          if (_event.code === 'Escape' || _event.code === 'Enter' ||
              _event.code === 'ArrowUp' || _event.code === 'ArrowDown' ||
              _event.code === 'Tab') {
            return 'pass'
          }
          // Block everything else (prevents :, /, Backspace, etc.)
          return true
        }],
      ]),
    })

    modeSelectorIndex.value = 0  // Reset to first item
    selectedModeValue.value = 'filter'  // Highlight first item
    await nextTick()
    // Focus the wrapper div for keyboard events
    modeSelectorRef.value?.focus()
  } else {
    keyboardManager.unregisterLayer('mode-selector')
  }
})

// Safety: unregister layer if component unmounts while mode selector is open
onUnmounted(() => {
  keyboardManager.unregisterLayer('mode-selector')
})

// Debounced sync to filter store (150ms delay) - regular filter mode
watchDebounced(
  localFilterText,
  (value) => {
    if (!isInputActive.value) {
      filterStore.setText(value)
    }
  },
  { debounce: 150 }
)

// Live filtering in "/" mode - sync commandText to filterStore
watchDebounced(
  commandText,
  (value) => {
    if (isFilterMode.value) {
      filterStore.setText(value)
      // Keep localFilterText in sync for when we exit filter mode
      localFilterText.value = value
    }
  },
  { debounce: 150 }
)

// Sync from store when cleared externally (e.g., route change)
watch(
  () => filterStore.text,
  (storeValue) => {
    if (storeValue !== localFilterText.value && !isInputActive.value) {
      localFilterText.value = storeValue
    }
  }
)


/**
 * Focus the main table after exiting command/filter input.
 * Uses direct DOM query since table is outside this component's scope.
 * Skips focusing if input is still active (e.g., suggestion expecting argument).
 */
function focusTable(): void {
  nextTick(() => {
    if (isInputActive.value) return
    const tableBody = document.querySelector('.table-body') as HTMLElement
    tableBody?.focus()
  })
}

/**
 * Handle click on input - show mode selector if empty
 */
function handleInputClick(): void {
  // Show mode selector only when input is empty and not already in a mode
  if (!inputValue.value && !isInputActive.value) {
    // Cancel any pending blur timeout before opening
    blurTimeout.clear()
    showModeSelector.value = true
    selectedModeValue.value = ''  // Reset selection
  }
}

/**
 * Handle input blur - deactivate mode and close selector
 */
function handleInputBlur(): void {
  // Don't close mode selector on blur - let click-outside handler manage it
  // This prevents the "blink" when clicking opens selector but blur closes it
  if (showModeSelector.value) {
    return
  }

  // Delay to allow click on dropdown items/suggestions to fire first
  blurTimeout.set(() => {
    // Deactivate command input when focus leaves
    // This ensures hotkeys work after clicking away
    if (commandInputStore.isActive) {
      commandInputStore.deactivate()
    }
  }, 150)
}

/**
 * Close mode selector and blur input
 * Used when clicking outside the dropdown
 */
function closeModeSelector(): void {
  showModeSelector.value = false
  const inputEl = inputRef.value?.$el?.querySelector('input') ?? inputRef.value?.$el
  inputEl?.blur()
}

/**
 * Select filter mode from dropdown.
 * If on detail page, navigates back to list first.
 */
function selectFilterMode(): void {
  showModeSelector.value = false

  // On detail page, navigate back to list before activating filter
  if (isDetailPage.value) {
    const cluster = encodeURIComponent(route.params.cluster as string)
    const resourceType = route.params.resourceType as string
    const ns = route.query.ns as string | undefined
    const listPath = ns
      ? `/c/${cluster}/${resourceType}?ns=${ns}`
      : `/c/${cluster}/${resourceType}`
    router.push(listPath)
  }

  commandInputStore.activateFilterMode()
}

/**
 * Select command mode from dropdown
 */
function selectCommandMode(): void {
  showModeSelector.value = false
  commandInputStore.activateCommandMode()
}

/**
 * Handle Enter in mode selector - select current item
 */
function handleModeSelectorEnter(): void {
  if (modeSelectorIndex.value === 0) {
    selectFilterMode()
  } else {
    selectCommandMode()
  }
}

/**
 * Handle Arrow navigation in mode selector
 */
function handleModeSelectorNav(direction: number): void {
  modeSelectorIndex.value = (modeSelectorIndex.value + direction + 2) % 2
  // Update Command's selectedModeValue to sync highlighting
  selectedModeValue.value = modeSelectorIndex.value === 0 ? 'filter' : 'command'
}

// Handle keydown in input
function handleKeyDown(event: KeyboardEvent) {
  // Mode selector: Command handles Arrow/Enter/Tab, we only handle Escape and printable input
  if (showModeSelector.value) {
    if (event.code === 'Escape') {
      event.preventDefault()
      showModeSelector.value = false
      return
    }

    // Printable input while mode selector is open - auto-select filter mode
    if (isPrintableKey(event)) {
      event.preventDefault()
      const latinChar = getLatinChar(event)
      if (latinChar) {
        showModeSelector.value = false
        commandInputStore.activateFilterMode(true)  // skipSelect - don't select typed char
        commandInputStore.setText(latinChar)
      }
      return
    }
    return
  }

  // Filter mode shortcuts (Command mode now handled by Command component)
  if (isInputActive.value) {
    switch (event.code) {
      case 'Escape':
        event.preventDefault()
        // Progressive dismissal: clear text first, then exit
        if (commandText.value) {
          commandInputStore.setText('')
        } else {
          commandInputStore.deactivate()
          // Explicitly blur input to ensure focus leaves
          const inputEl = inputRef.value?.$el?.querySelector('input') ?? inputRef.value?.$el
          inputEl?.blur()
          focusTable()
        }
        return
      case 'Enter':
        event.preventDefault()
        executeCommand()
        focusTable()
        return
      case 'Backspace':
        // Let browser handle backspace normally
        return
    }

    // Layout-agnostic input: force Latin for printable characters
    // This allows typing commands like ":po" on Russian/Arabic layouts
    if (isPrintableKey(event)) {
      const latinChar = getLatinChar(event)
      if (latinChar) {
        event.preventDefault()
        // Check if input has selected text — replace selection instead of appending
        const el = inputRef.value?.$el?.querySelector('input') ?? inputRef.value?.$el
        if (el instanceof HTMLInputElement && el.selectionStart !== null && el.selectionStart !== el.selectionEnd) {
          const start = el.selectionStart
          const end = el.selectionEnd ?? start
          commandInputStore.setText(
            commandText.value.slice(0, start) + latinChar + commandText.value.slice(end)
          )
        } else {
          commandInputStore.setText(commandText.value + latinChar)
        }
      }
    }
    return
  }

  // Neutral mode on list view - auto-activate filter mode on printable input
  if (isFilterActive.value && isPrintableKey(event)) {
    event.preventDefault()
    const latinChar = getLatinChar(event)
    if (latinChar) {
      // Activate filter mode and add the typed character
      commandInputStore.activateFilterMode(true)  // skipSelect - don't select typed char
      commandInputStore.setText(latinChar)
    }
    return
  }

  // Regular filter mode - Escape and Enter
  switch (event.code) {
    case 'Escape':
      event.preventDefault()
      if (localFilterText.value) {
        // First Escape: clear filter text
        localFilterText.value = ''
        filterStore.clear()
      } else {
        // Second Escape: blur input and focus table
        focusTable()
      }
      break
    case 'Enter':
      // Apply filter immediately (bypass debounce) and focus table
      event.preventDefault()
      filterStore.setText(localFilterText.value)
      focusTable()
      break
  }
}

// Execute command (for filter mode from old Input - command mode now uses handleCommandEnter)
function executeCommand() {
  if (isFilterMode.value) {
    // Apply filter immediately
    // Save value before deactivate() clears commandText
    const filterValue = commandText.value
    filterStore.setText(filterValue)
    localFilterText.value = filterValue
    commandInputStore.deactivate()
  }
}

// Execute a command string using the parser
function executeCommandString(cmd: string) {
  const parsed = parseCommand(cmd, aliasStore.mergedAliases)

  if (!parsed.valid) {
    console.log('[CommandPaletteHeader] Invalid command:', parsed.error)
    return
  }

  switch (parsed.type) {
    case 'resource':
      navigateToResource(parsed.resource!)
      break

    case 'namespace':
      switchNamespace(parsed.namespace!)
      break

    case 'context':
      switchContext(parsed.context!)
      break

    case 'help':
      // TODO: Open help modal
      console.log('[CommandPaletteHeader] Help requested')
      break

    case 'filter':
      filterStore.setText(parsed.filter!)
      localFilterText.value = parsed.filter!
      break

    default:
      console.log('[CommandPaletteHeader] Unknown command type:', parsed.type)
  }
}

// Execute a suggestion (when clicked or Enter pressed with selection)
function executeSuggestion(suggestion: CommandSuggestion) {
  // Resource suggestions - navigate directly without parsing
  // parseCommand() only knows static RESOURCE_ALIASES, not dynamic CRDs
  if (suggestion.icon === 'box' || suggestion.icon === 'puzzle') {
    navigateToResource(suggestion.value)
    commandInputStore.deactivate()
    return
  }

  // Other commands (ns, ctx, help) go through parser
  executeCommandString(suggestion.value)
  commandInputStore.deactivate()
}

// Navigate to a resource type (preserves current namespace)
function navigateToResource(resourceType: string) {
  const clusterId = (router.currentRoute.value.params.cluster as string) || contextStore.cluster
  if (clusterId) {
    // Resolve to full key (e.g., 'deployments' → 'apps.deployments')
    const fullKey = discoveryStore.resolveResourceKey(resourceType) ?? resourceType
    const ns = contextStore.namespace
    const encoded = encodeURIComponent(clusterId)
    const path = ns
      ? `/c/${encoded}/${fullKey}?ns=${ns}`
      : `/c/${encoded}/${fullKey}`
    router.push(path)
  } else {
    console.warn('[CommandPaletteHeader] No cluster selected')
  }
}

// Switch namespace
function switchNamespace(namespace: string) {
  const currentRoute = router.currentRoute.value
  const query = {
    ...currentRoute.query,
    ns: namespace === 'all' ? undefined : namespace,
  }
  router.push({ path: currentRoute.path, query })
}

// Switch context/cluster. `typed` is a context or a remote cluster's display name,
// resolved to the context by findTypedCluster; an unknown argument stays as typed.
// Healthy pushes directly, the rest goes through probeAndSwitch. On Wails the
// probe answers before its verdict, so the push happens at once and the view
// shows "Connecting…" (the cluster page's body) until the verdict arrives;
// on gRPC-Web a failed probe stops the push. Guards: probeAndSwitch's
// supersession ref + the route snapshot below.
async function switchContext(typed: string) {
  const cluster = findTypedCluster(typed, clusters.value)
  const context = cluster?.context ?? typed
  const currentResourceType = route.params.resourceType as string | undefined
  // Parity invert (lockstep with onClusterItemClick): HEALTHY, a remote
  // cluster or a missing one pushes directly; the rest routes through probe.
  // PRESERVE the `!cluster ||` null-cluster direct-push sub-clause.
  if (!cluster || switchesWithoutProbe(cluster)) {
    router.push(buildClusterPath(context, currentResourceType))
    return
  }
  const initialCluster = route.params.cluster as string | undefined
  const shouldSwitch = await clustersStore.probeAndSwitch(context)
  if (!shouldSwitch) return
  if (route.params.cluster !== initialCluster) return

  // The cluster may have been deleted mid-probe.
  const stillExists = clustersStore.clusters.find(c => c.context === context)
  if (!stillExists) return

  router.push(buildClusterPath(context, currentResourceType))
}

// Navigate to a recent view
function navigateToView(path: string): void {
  router.push(path)
}

// Remove a view from history
function handleRecentRemove(path: string): void {
  recentViewsStore.removeView(path)
}

// Clear filter
function clearFilter(): void {
  if (isInputActive.value) {
    commandInputStore.deactivate()
  } else {
    localFilterText.value = ''
    filterStore.clear()
  }
}

// ============================================
// Command mode handlers (for Command component)
// ============================================

/**
 * Handle Tab in command mode - accept current suggestion
 */
function handleCommandTab(): void {
  if (suggestions.value.length > 0) {
    const valueToUse = selectedValue.value || suggestions.value[0].value
    if (commandRef.value) {
      commandRef.value.filterState.search = valueToUse
    }
  }
}

/**
 * Handle Enter in command mode - execute command
 */
function handleCommandEnter(): void {
  // If a suggestion is selected via v-model, use it
  if (selectedValue.value) {
    const suggestion = suggestions.value.find(s => s.value === selectedValue.value)
    if (suggestion) {
      handleSuggestionSelect(suggestion)
      return
    }
  }

  // Otherwise execute typed text
  const search = commandRef.value?.filterState.search?.trim()
  if (search) {
    executeCommandString(search)
  }
  commandInputStore.deactivate()
  focusTable()
}

/**
 * Handle Escape in command mode - progressive dismissal
 */
function handleCommandEscape(event: KeyboardEvent): void {
  const search = commandRef.value?.filterState.search
  if (search) {
    // First Escape: clear text
    event.preventDefault()
    commandRef.value!.filterState.search = ''
  } else {
    // Second Escape: close and focus table
    event.preventDefault()
    commandInputStore.deactivate()
    focusTable()
  }
}

/**
 * Handle suggestion select in command mode
 */
function handleSuggestionSelect(suggestion: CommandSuggestion): void {
  // Check for trailing space BEFORE closing (expects argument)
  if (suggestion.value.endsWith(' ')) {
    // Fill input with partial command (e.g., "ns ")
    if (commandRef.value) {
      commandRef.value.filterState.search = suggestion.value
    }
    // Reset selected value for fresh navigation
    selectedValue.value = ''
    // Keep open - don't deactivate, don't execute
    return
  }

  // Execute the full command
  executeSuggestion(suggestion)
}

/**
 * Clear command input text
 */
function clearCommandInput(): void {
  if (commandRef.value) {
    commandRef.value.filterState.search = ''
  }
}

// Get icon component for suggestion
function getSuggestionIcon(icon?: string) {
  switch (icon) {
    case 'folder':
      return Folder
    case 'server':
      return Server
    case 'help-circle':
      return HelpCircle
    default:
      return Box
  }
}

// Expose switchContext for component-level testing.
// switchContext is otherwise a private <script setup> function; exposing it
// lets the parity tests exercise the UNHEALTHY probe path + the
// existence guard directly without driving the full dropdown UI.
defineExpose({ switchContext })
</script>

<template>
  <header class="flex h-12 shrink-0 items-center gap-2 border-b border-border bg-background px-4">
    <!-- Sidebar trigger -->
    <SidebarTrigger class="-ml-1" />
    <Separator orientation="vertical" class="mr-2 h-4" />

    <!-- Pin button (shown on list views only) -->
    <Tooltip v-if="showPinButton">
      <TooltipTrigger as-child>
        <Button
          variant="ghost"
          size="icon"
          class="size-8 shrink-0"
          :class="[
            isActivePinned ? 'text-primary' : 'text-muted-foreground',
            isPinDisabled && 'opacity-50 cursor-not-allowed',
          ]"
          :aria-disabled="isPinDisabled"
          aria-label="Pin this view"
          @click="handlePinClick"
        >
          <Pin class="size-4" :fill="isActivePinned ? 'currentColor' : 'none'" />
        </Button>
      </TooltipTrigger>
      <TooltipContent side="bottom">
        {{ pinTooltip }}
      </TooltipContent>
    </Tooltip>

    <!-- Command/Filter input with suggestions -->
    <div ref="inputContainerRef" class="relative w-[42rem]">
      <!-- Command mode: full Command pattern -->
      <Command
        v-if="isCommandMode"
        ref="commandRef"
        v-model="selectedValue"
        :should-filter="false"
        class="relative !bg-transparent !rounded-none !overflow-visible"
        @keydown.tab.prevent="handleCommandTab"
        @keydown.enter.prevent="handleCommandEnter"
        @keydown.escape="handleCommandEscape"
      >
        <!-- Mode indicator inside Command -->
        <div class="absolute left-2.5 top-1/2 -translate-y-1/2 flex items-center gap-1 z-10 pointer-events-none">
          <CommandIcon class="size-4 text-primary" />
          <span class="text-primary font-mono text-sm">:</span>
        </div>

        <CommandInput
          placeholder="Type command... (pod, deploy, ns default)"
          class="h-8 pl-10 text-sm border border-input rounded-md bg-background ring-2 ring-primary/50"
          wrapper-class="border-0 px-0"
          hide-icon
          :style="commandRef?.filterState?.search ? { backgroundColor: 'var(--filter-active)' } : undefined"
        />

        <!-- Suggestions list (Teleported for proper positioning) -->
        <Teleport to="body">
          <!-- Click outside to close suggestions -->
          <div
            v-if="suggestions.length > 0"
            class="fixed inset-0"
            style="z-index: 9998"
            @click="commandInputStore.deactivate(); focusTable()"
          />
          <CommandList
            v-if="suggestions.length > 0"
            :style="dropdownStyle"
            class="bg-popover border border-border rounded-md shadow-lg max-h-64 overflow-y-auto"
          >
            <CommandGroup>
              <CommandItem
                v-for="suggestion in suggestions"
                :key="suggestion.value"
                :value="suggestion.value"
                :clear-on-select="false"
                class="flex items-center gap-3 px-3 py-2"
                @select="handleSuggestionSelect(suggestion)"
              >
                <component
                  :is="getSuggestionIcon(suggestion.icon)"
                  class="size-4 text-muted-foreground shrink-0"
                />
                <div class="flex-1 min-w-0">
                  <div class="flex items-center gap-2">
                    <span class="font-mono text-sm">{{ suggestion.label }}</span>
                    <span
                      v-if="suggestion.category"
                      class="text-[10px] px-1.5 py-0.5 rounded bg-muted text-muted-foreground"
                    >
                      {{ suggestion.category }}
                    </span>
                  </div>
                  <p v-if="suggestion.description" class="text-xs text-muted-foreground truncate">
                    {{ suggestion.description }}
                  </p>
                </div>
            </CommandItem>
          </CommandGroup>
        </CommandList>
        </Teleport>

        <!-- Clear button for command mode -->
        <Button
          v-if="commandRef?.filterState?.search"
          variant="ghost"
          size="icon"
          class="absolute right-1 top-1/2 -translate-y-1/2 size-6 z-10"
          @click="clearCommandInput"
        >
          <X class="size-3" />
        </Button>
      </Command>

      <!-- Filter mode or regular: simple input -->
      <template v-else>
        <!-- Mode indicator -->
        <div class="absolute left-2.5 top-1/2 -translate-y-1/2 flex items-center gap-1 z-10">
          <template v-if="isFilterMode">
            <Filter class="size-4 text-primary" />
            <span class="text-primary font-mono text-sm">/</span>
          </template>
          <template v-else>
            <Search class="size-4 text-muted-foreground" />
          </template>
        </div>

        <Input
          ref="inputRef"
          v-model="inputValue"
          type="text"
          title=""
          :placeholder="placeholderText"
          class="h-8 text-sm transition-all"
          :class="[
            isInputActive ? 'pl-14 ring-2 ring-primary/50' : 'pl-8',
            !isInputEnabled && 'opacity-50 cursor-not-allowed'
          ]"
          :style="inputValue ? { backgroundColor: 'var(--filter-active)' } : undefined"
          :disabled="!isInputEnabled"
          @keydown="handleKeyDown"
          @click="handleInputClick"
          @blur="handleInputBlur"
        />

        <!-- Clear button -->
        <Button
          v-if="inputValue || isInputActive"
          variant="ghost"
          size="icon"
          class="absolute right-1 top-1/2 -translate-y-1/2 size-6 z-10"
          @click="clearFilter"
        >
          <X class="size-3" />
        </Button>
      </template>

      <!-- Mode selector dropdown (Teleported for proper positioning) -->
      <Teleport to="body">
        <div
          v-if="showModeSelector"
          ref="modeSelectorRef"
          :style="dropdownStyle"
          tabindex="0"
          class="border border-border rounded-md shadow-lg bg-popover outline-none"
          @keydown.escape.prevent="closeModeSelector"
          @keydown.enter.prevent="handleModeSelectorEnter"
          @keydown.arrow-down.prevent="handleModeSelectorNav(1)"
          @keydown.arrow-up.prevent="handleModeSelectorNav(-1)"
        >
          <Command
            v-model="selectedModeValue"
            class="!h-auto !bg-transparent !rounded-none"
          >
          <CommandList class="max-h-none">
            <CommandGroup>
              <CommandItem
                value="filter"
                class="flex items-center gap-3 px-3 py-2"
                @select="selectFilterMode"
              >
                <Filter class="size-4 text-muted-foreground" />
                <div class="flex-1">
                  <div class="flex items-center gap-2">
                    <span class="text-sm">Filter</span>
                    <kbd class="px-1.5 py-0.5 bg-muted rounded text-[10px] font-mono">/</kbd>
                  </div>
                  <p class="text-xs text-muted-foreground">Search and filter resources</p>
                </div>
              </CommandItem>
              <CommandItem
                value="command"
                class="flex items-center gap-3 px-3 py-2"
                @select="selectCommandMode"
              >
                <CommandIcon class="size-4 text-muted-foreground" />
                <div class="flex-1">
                  <div class="flex items-center gap-2">
                    <span class="text-sm">Command</span>
                    <kbd class="px-1.5 py-0.5 bg-muted rounded text-[10px] font-mono">:</kbd>
                  </div>
                  <p class="text-xs text-muted-foreground">Navigate, switch namespace/cluster</p>
                </div>
              </CommandItem>
            </CommandGroup>
          </CommandList>
        </Command>
        </div>

        <!-- Click outside to close mode selector -->
        <div
          v-if="showModeSelector"
          class="fixed inset-0"
          style="z-index: 9998"
          @click="closeModeSelector"
        />
      </Teleport>
    </div>

    <!-- Mode hint -->
    <div v-if="!isInputActive" class="hidden md:flex items-center gap-1 text-xs text-muted-foreground">
      <kbd class="px-1.5 py-0.5 bg-muted rounded text-[10px] font-mono">:</kbd>
      <span>cmd</span>
      <kbd class="ml-2 px-1.5 py-0.5 bg-muted rounded text-[10px] font-mono">/</kbd>
      <span>filter</span>

      <!-- Filter syntax help -->
      <Tooltip>
        <TooltipTrigger as-child>
          <button class="ml-2 px-1.5 py-0.5 bg-muted rounded text-[10px] font-mono hover:bg-accent transition-colors">
            ?
          </button>
        </TooltipTrigger>
        <TooltipContent side="bottom" class="max-w-xs">
          <FilterSyntaxHelp />
        </TooltipContent>
      </Tooltip>
    </div>

    <!-- Spacer -->
    <div class="flex-1" />

    <!-- Density selector -->
    <DensitySelector />

    <!-- Recent views dropdown -->
    <DropdownMenu v-if="recentViews.length > 0">
      <DropdownMenuTrigger as-child>
        <Button variant="ghost" size="sm" class="gap-1 text-muted-foreground">
          Recent
          <ChevronDown class="size-4" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" class="min-w-56 max-h-[60vh] overflow-y-auto">
        <DropdownMenuItem
          v-for="view in recentViews"
          :key="view.path"
          class="group cursor-pointer py-2"
          @click="navigateToView(view.path)"
        >
          <RecentViewItem
            :view="view"
            @remove="handleRecentRemove"
          />
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  </header>
</template>
