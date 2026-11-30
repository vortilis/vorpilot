<template>
  <header class="yaml-editor-header" :class="{ 'yaml-editor-header--compact': compact }">
    <div class="yaml-editor-header__info">
      <!-- Status indicators (all modes — NOT createMode-specific) -->
      <span v-if="indicatorState === 'view'" class="status-indicator status-indicator--muted">
        VIEW
      </span>
      <span v-else-if="indicatorState === 'edit'" class="status-indicator status-indicator--primary">
        EDIT
      </span>
      <span v-else-if="indicatorState === 'unsaved'" class="status-indicator status-indicator--warning">
        unsaved
      </span>
      <span v-else-if="indicatorState === 'error'" class="status-indicator status-indicator--error">
        <AlertCircle class="size-3.5" />
        <span class="ml-0.5">{{ validationStatusText }}</span>
      </span>

      <!-- Size limit exceeded indicator (createMode only) -->
      <span v-if="isOverSizeLimit" class="status-indicator status-indicator--error">
        {{ Math.round(contentSizeBytes / 1024) }}/512 KB
      </span>

      <!-- Resource version (for debugging/info, not shown in createMode) -->
      <span v-if="resourceVersion && !createMode" class="resource-version">
        v{{ resourceVersion }}
      </span>

      <!-- Save button (createMode only) -->
      <template v-if="createMode">
        <!-- Active template: Save / Save As... split button -->
        <template v-if="activeTemplateShortName">
          <div class="template-save-split">
            <Tooltip>
              <TooltipTrigger as-child>
                <Button
                  variant="ghost"
                  size="sm"
                  :disabled="!hasUnsavedTemplateChanges || !isYamlValid || isOverSizeLimit"
                  @click="emit('save-to-active-template')"
                  class="template-save-split__main"
                >
                  <SaveIcon class="size-4" />
                  <span class="ml-1">Save</span>
                  <kbd class="ml-1 text-[10px] opacity-50">Ctrl+S</kbd>
                </Button>
              </TooltipTrigger>
              <TooltipContent side="bottom">
                <span>Save to "{{ activeTemplate?.shortName }}"</span>
              </TooltipContent>
            </Tooltip>
            <DropdownMenu>
              <DropdownMenuTrigger as-child>
                <Button
                  variant="ghost"
                  size="sm"
                  class="template-save-split__arrow"
                >
                  <ChevronDown class="size-3" />
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem
                  @click="emit('show-save-template-dialog')"
                  :disabled="!isYamlValid || isOverSizeLimit"
                >
                  <PlusCircle class="size-4 mr-2" /> Save As...
                  <span v-if="isOverSizeLimit" class="ml-auto text-xs text-destructive">Too large</span>
                  <span v-else-if="!isYamlValid" class="ml-auto text-xs text-destructive">Fix YAML first</span>
                  <span v-else class="ml-auto text-xs text-muted-foreground">Ctrl+Shift+S</span>
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        </template>

        <!-- No active template + has content: plain Save As... button -->
        <Button
          v-else-if="editedManifest.trim()"
          variant="ghost"
          size="sm"
          :disabled="!isYamlValid || isOverSizeLimit"
          @click="emit('show-save-template-dialog')"
        >
          <PlusCircle class="size-4" />
          <span class="ml-1">Save As...</span>
        </Button>
        <!-- Empty editor: nothing shown -->
      </template>

      <!-- Template actions inline (when active template in createMode) -->
      <template v-if="createMode && activeTemplate">
        <div class="header-divider" />

        <!-- Default template: Restore + macro hint -->
        <Button
          v-if="activeTemplate.isDefault && isDefaultTemplateModified"
          variant="ghost"
          size="sm"
          class="h-6 px-2 text-xs"
          @click="emit('restore-default-template')"
        >
          <RotateCcw class="size-3 mr-1" /> Restore
        </Button>

        <!-- User template: Rename / Macro / Delete -->
        <template v-if="!activeTemplate.isDefault">
          <Button
            variant="ghost"
            size="sm"
            class="h-6 px-2 text-xs"
            @click="emit('start-edit', activeTemplate.shortName)"
          >
            <PencilIcon class="size-3 mr-1" /> Rename
          </Button>

          <DropdownMenu>
            <DropdownMenuTrigger as-child>
              <Button variant="ghost" size="sm" class="h-6 px-2 text-xs">
                <Send class="size-3 mr-1" />
                Macro
                <span v-if="activeTemplate.macroNumber" class="ml-1 font-mono">
                  {{ altKey }}{{ activeTemplate.macroNumber }}
                </span>
                <ChevronDown class="size-3 ml-1" />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start">
              <DropdownMenuItem
                v-for="num in macroNumbers"
                :key="num"
                class="flex items-center justify-between"
                @click="emit('assign-macro', activeTemplate.shortName, num)"
              >
                <span class="flex items-center">
                  <Check
                    class="mr-2 size-4"
                    :class="activeTemplate.macroNumber === num ? 'opacity-100' : 'opacity-0'"
                  />
                  <span v-if="getMacroOwner(num)" class="font-mono text-xs">
                    {{ getMacroOwner(num) }}
                  </span>
                  <span v-else class="text-muted-foreground text-xs">empty</span>
                </span>
                <span class="text-muted-foreground text-xs ml-3 tabular-nums">{{ num }}</span>
              </DropdownMenuItem>
              <template v-if="activeTemplate.macroNumber">
                <DropdownMenuSeparator />
                <DropdownMenuItem
                  class="text-muted-foreground"
                  @click="emit('clear-macro', activeTemplate.shortName)"
                >
                  Clear macro
                </DropdownMenuItem>
              </template>
            </DropdownMenuContent>
          </DropdownMenu>

          <Button
            variant="ghost"
            size="sm"
            class="h-6 px-2 text-xs text-destructive hover:text-destructive"
            @click="emit('delete-template', activeTemplate.shortName)"
          >
            <Trash2 class="size-3 mr-1" /> Delete
          </Button>
        </template>

        <!-- Built-in template macro hint (both share Alt+1, by mode) -->
        <span v-if="activeTemplate.isDefault" class="text-xs text-muted-foreground ml-1">
          Macro: {{ altKey }}{{ activeTemplate.macroNumber }}<template v-if="inactiveBuiltinMode">
            when {{ inactiveBuiltinMode }} is selected</template>
        </span>
      </template>

      <!-- View mode toggle: Full / Clean (not shown in createMode) -->
      <div v-if="!createMode" class="flex items-center gap-0.5 ml-2">
        <Tooltip>
          <TooltipTrigger as-child>
            <Button
              variant="ghost"
              size="sm"
              @click="emit('toggle-view-mode', 'full')"
              :class="{ 'bg-accent': viewMode === 'full' }"
              :disabled="loading"
              class="h-6 px-1.5 text-xs"
            >
              <FileText class="size-3.5 mr-0.5" />
              Full
              <kbd class="ml-1 text-[10px] opacity-50">{{ altKey }}F</kbd>
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom" :side-offset="4">
            Full manifest with status and metadata
          </TooltipContent>
        </Tooltip>
        <Tooltip>
          <TooltipTrigger as-child>
            <Button
              variant="ghost"
              size="sm"
              @click="emit('toggle-view-mode', 'clean')"
              :class="{ 'bg-accent': viewMode === 'clean' }"
              :disabled="loading"
              class="h-6 px-1.5 text-xs"
            >
              <FileCode class="size-3.5 mr-0.5" />
              Clean
              <kbd class="ml-1 text-[10px] opacity-50">{{ altKey }}C</kbd>
            </Button>
          </TooltipTrigger>
          <TooltipContent side="bottom" :side-offset="4">
            Clean manifest without runtime fields
          </TooltipContent>
        </Tooltip>
      </div>
    </div>

    <div class="yaml-editor-header__actions">
      <!-- Toggle mode button (not shown in createMode) -->
      <Button
        v-if="!createMode"
        variant="ghost"
        size="sm"
        @click="emit('toggle-mode')"
        :disabled="loading"
      >
        <component :is="mode === 'edit' ? EyeIcon : PencilIcon" class="size-4 mr-1" />
        {{ mode === 'edit' ? 'View' : 'Edit' }}
        <!-- Show E hotkey only in routed view (not in panel) -->
        <kbd v-if="!compact && mode === 'view'" class="ml-1 text-xs opacity-50">E</kbd>
      </Button>

      <!-- History dropdown (createMode only, when has history) -->
      <DropdownMenu v-if="createMode && hasHistory">
        <DropdownMenuTrigger as-child>
          <Button variant="ghost" size="sm">
            <History class="size-4" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="end" class="max-h-80 overflow-y-auto min-w-64">
          <Tooltip v-for="entry in historyEntries" :key="entry.id">
            <TooltipTrigger as-child>
              <DropdownMenuItem
                @click="emit('load-history-entry', entry.id)"
                class="flex items-center gap-2"
              >
                <component
                  :is="entry.result === 'success' ? CheckCircle : XCircle"
                  :class="entry.result === 'success' ? 'text-status-success' : 'text-status-error'"
                  class="size-4 shrink-0"
                />
                <span class="tabular-nums text-xs text-muted-foreground shrink-0">
                  {{ formatEntryTime(entry.timestamp) }}
                </span>
                <span class="truncate flex-1">
                  {{ entry.templateName || entry.resourceList[0]?.name || 'manifest' }}
                </span>
                <span class="text-xs text-muted-foreground capitalize shrink-0">
                  {{ entry.action }}
                </span>
                <span
                  v-if="!entry.manifest"
                  class="text-xs text-muted-foreground shrink-0"
                >
                  (no data)
                </span>
              </DropdownMenuItem>
            </TooltipTrigger>
            <TooltipContent side="left" class="max-w-xs font-mono">
              <pre class="text-xs whitespace-pre-wrap">{{ entry.manifestPreview }}</pre>
            </TooltipContent>
          </Tooltip>

          <DropdownMenuSeparator />
          <DropdownMenuItem
            @click="emit('clear-history')"
            class="text-muted-foreground"
          >
            <Trash2 class="size-4 mr-2" />
            Clear History
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>

      <!-- Save/Deploy button -->
      <template v-if="mode === 'edit' || createMode">
        <!-- CreateMode: Dropdown with Apply/Delete -->
        <DropdownMenu v-if="createMode">
          <DropdownMenuTrigger as-child>
            <Button
              variant="default"
              size="sm"
              :disabled="!editedManifest || saving || !isYamlValid"
            >
              <SaveIcon v-if="!saving" class="size-4 mr-1" />
              <Loader2 v-else class="size-4 mr-1 animate-spin" />
              {{ saving ? 'Processing...' : 'Deploy' }}
              <ChevronDown class="size-3 ml-1" />
            </Button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="end">
            <DropdownMenuItem
              @click="emit('deploy')"
              :disabled="!editedManifest || saving || !isYamlValid"
            >
              <Upload class="size-4 mr-2" />
              Apply to Cluster
              <span class="ml-auto text-xs text-muted-foreground">Ctrl+Shift+A</span>
            </DropdownMenuItem>
            <DropdownMenuItem
              @click="emit('delete-manifest')"
              :disabled="!editedManifest || saving || !isYamlValid"
              class="text-destructive focus:text-destructive"
            >
              <Trash2 class="size-4 mr-2" />
              Delete from Cluster
              <span class="ml-auto text-xs text-muted-foreground">Ctrl+Shift+D</span>
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>

        <!-- Edit mode: regular Save button -->
        <Tooltip v-else>
          <TooltipTrigger as-child>
            <span class="inline-flex">
              <Button
                variant="default"
                size="sm"
                @click="emit('save')"
                :disabled="!hasUnsavedChanges || saving || !isYamlValid"
              >
                <SaveIcon v-if="!saving" class="size-4 mr-1" />
                <Loader2 v-else class="size-4 mr-1 animate-spin" />
                {{ saving ? 'Saving...' : 'Save' }}
                <kbd class="ml-1 text-xs opacity-50">Ctrl+S</kbd>
              </Button>
            </span>
          </TooltipTrigger>
          <TooltipContent side="bottom">
            {{ !isYamlValid ? 'Fix YAML syntax errors first' : 'Save changes (Ctrl+S)' }}
          </TooltipContent>
        </Tooltip>
      </template>

      <!-- Show Diff button (edit mode with changes, in createMode only with active template) -->
      <Button
        v-if="mode === 'edit' && hasUnsavedChanges && (!createMode || activeTemplateShortName)"
        variant="ghost"
        size="sm"
        @click="emit('toggle-diff')"
        :class="{ 'bg-accent': showDiff }"
      >
        <div class="flex flex-col leading-tight">
          <span class="inline-flex items-center">
            <GitCompare class="size-4 mr-1" />
            <span>{{ showDiff ? 'Hide Diff' : 'Show Diff' }}</span>
          </span>
          <kbd class="mt-0.5 text-[10px] opacity-50">Ctrl+D</kbd>
        </div>
      </Button>
      <!-- Discard button (edit mode with changes) -->
      <Button
        v-if="mode === 'edit' && hasUnsavedChanges"
        variant="ghost"
        size="sm"
        @click="emit('discard')"
      >
        Discard
      </Button>
    </div>
  </header>
</template>

<script setup lang="ts">
/**
 * YamlEditorHeader - Header component for YamlEditor.
 *
 * Contains:
 * - Status indicators (view/edit/unsaved/error)
 * - Save buttons with template actions inline
 * - History dropdown (standalone)
 * - View mode toggle (Full/Clean)
 * - Deploy/Save actions
 * - Diff toggle and Discard buttons
 *
 * Note: Template carousel removed — templates now live in TemplateSidebar.vue.
 * TemplateActionBar merged into this header — template actions shown inline.
 */
import { Button } from '@/components/ui/button'
import { Tooltip, TooltipContent, TooltipTrigger } from '@/components/ui/tooltip'
import {
  DropdownMenu,
  DropdownMenuTrigger,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
} from '@/components/ui/dropdown-menu'
import type { YamlTemplate } from '@/stores/yamlTemplatesStore'
import type { HistoryEntry } from '@/stores/yamlEditorHistoryStore'

// Icons
import {
  Eye as EyeIcon,
  Pencil as PencilIcon,
  Save as SaveIcon,
  Loader2,
  AlertCircle,
  FileText,
  FileCode,
  PlusCircle,
  Trash2,
  ChevronDown,
  Upload,
  GitCompare,
  Send,
  RotateCcw,
  Check,
  History,
  CheckCircle,
  XCircle,
} from 'lucide-vue-next'

withDefaults(defineProps<{
  // Mode & flags
  createMode?: boolean
  mode: 'view' | 'edit'
  compact?: boolean

  // Indicator state
  indicatorState: 'view' | 'edit' | 'unsaved' | 'error'
  validationStatusText: string
  isOverSizeLimit: boolean
  contentSizeBytes: number
  resourceVersion: string

  // State
  editedManifest: string
  saving: boolean
  loading: boolean
  isYamlValid: boolean
  hasUnsavedChanges: boolean
  showDiff: boolean
  viewMode: 'full' | 'clean'

  // Templates (active template only — sidebar handles full list)
  activeTemplateShortName: string | null
  activeTemplate: YamlTemplate | null
  hasUnsavedTemplateChanges: boolean

  // Template actions (merged from TemplateActionBar)
  isDefaultTemplateModified: boolean
  macroNumbers: readonly number[]
  getMacroOwner: (num: number) => string | undefined
  /** For an open built-in that Alt+1 does not deploy now, the mode that would ('Node' / 'Shell'). */
  inactiveBuiltinMode?: 'Node' | 'Shell' | null

  // History
  hasHistory: boolean
  historyEntries: HistoryEntry[]

  // Platform
  altKey: string

  // Functions (prop-functions instead of emit)
  formatEntryTime: (timestamp: number) => string
}>(), {
  createMode: false,
  compact: false,
  inactiveBuiltinMode: null,
})

const emit = defineEmits<{
  // Template save actions
  'save-to-active-template': []
  'show-save-template-dialog': []

  // Template management (merged from TemplateActionBar)
  'start-edit': [shortName: string]
  'assign-macro': [shortName: string, num: number]
  'clear-macro': [shortName: string]
  'delete-template': [shortName: string]
  'restore-default-template': []

  // History
  'load-history-entry': [entryId: string]
  'clear-history': []

  // Mode actions
  'toggle-mode': []
  'toggle-view-mode': [mode: 'full' | 'clean']

  // Operations
  'deploy': []
  'delete-manifest': []
  'save': []
  'toggle-diff': []
  'discard': []
}>()
</script>

<style scoped>
.yaml-editor-header {
  display: flex;
  justify-content: space-between;
  align-items: stretch;
  padding: 0.5rem 1rem;
  border-bottom: 1px solid var(--border);
  background: var(--muted);
}

.yaml-editor-header--compact {
  padding: 0.25rem 0.5rem;
}

.yaml-editor-header__info {
  display: flex;
  align-items: stretch;
  gap: 0.5rem;
}

.yaml-editor-header__info :deep(button),
.yaml-editor-header__info .inline-flex {
  height: 100%;
}

.yaml-editor-header__actions {
  display: flex;
  align-items: stretch;
  gap: 0.5rem;
}

.yaml-editor-header__actions :deep(button),
.yaml-editor-header__actions .inline-flex {
  height: 100%;
}

.resource-version {
  font-size: 0.7rem;
  color: var(--muted-foreground);
  font-family: monospace;
}

.status-indicator {
  font-size: 0.7rem;
  display: flex;
  align-items: center;
  padding: 0.125rem 0.375rem;
  border-radius: var(--radius-xs);
  white-space: nowrap;
}

.status-indicator--error {
  color: var(--status-error);
  background: color-mix(in oklch, var(--status-error) 15%, transparent);
}

.status-indicator--warning {
  color: var(--status-warning);
  background: color-mix(in oklch, var(--status-warning) 15%, transparent);
}

.status-indicator--primary {
  color: var(--primary);
  background: color-mix(in oklch, var(--primary) 15%, transparent);
  font-weight: 600;
  text-transform: uppercase;
}

.status-indicator--muted {
  color: var(--muted-foreground);
  background: var(--muted);
  font-weight: 600;
  text-transform: uppercase;
}

.template-save-split {
  display: flex;
  align-items: stretch;
  border: 1px solid var(--border);
  border-radius: var(--radius-sm);
  overflow: hidden;
}

.template-save-split__main {
  border: none !important;
  border-radius: 0;
  border-right: 1px solid var(--border) !important;
}

.template-save-split__arrow {
  border: none !important;
  border-radius: 0;
  padding: 0 0.25rem;
  min-width: auto;
}

.header-divider {
  width: 1px;
  height: 16px;
  background: var(--border);
  flex-shrink: 0;
  align-self: center;
}
</style>
