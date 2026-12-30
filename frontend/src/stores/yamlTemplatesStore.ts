/**
 * YamlTemplatesStore - Manages saved YAML templates for Deploy view.
 *
 * Features:
 * - Save/load frequently used YAML manifests
 * - Short name (max 2 words) as unique identifier and display label
 * - Optional description shown in tooltip
 * - localStorage persistence, per user where people are told apart
 *   (useUserScopedKey). What is saved before the user is known joins their
 *   templates once they are
 * - Alphabetical sorting by short name
 * - otherTemplatesOrder: user-defined drag & drop order for non-macro templates
 * - macroTemplates: templates with macroNumber sorted ascending (built-in first)
 * - otherTemplates: templates without macroNumber, ordered by otherTemplatesOrder
 *
 * Built-in templates: two, both `isDefault` and both on macro slot 1 —
 * `debugPod` (Node: privileged, node access, cluster-admin kubectl) and
 * `shellPod` (Shell: one namespace, no host access). Their content is the
 * person's to edit (each keeps its own edits and Restore); they cannot be
 * renamed, deleted or moved to another slot. Which one slot 1 deploys is the
 * built-in mode: the person's explicit choice (stored per user where people
 * are told apart, through useUserScopedKey), else a default — Shell while the
 * identity is unknown, Node on Desktop and Server CE, else by isAdmin. isAdmin
 * is a default only; the cluster still decides what is allowed.
 *
 * Usage:
 *   const store = useYamlTemplatesStore()
 *   store.add('deploy', content, 'Creates a basic deployment')
 *   store.sortedTemplates // => built-ins first, then alphabetically
 *   store.macroTemplates  // => slot-1 built-in, then macro-assigned templates
 *   store.otherTemplates  // => non-macro templates in user-defined order
 */

import { defineStore } from 'pinia'
import { ref, computed, watch } from 'vue'
import debugPodContent from '@/assets/templates/debug-pod.yaml?raw'
import shellPodContent from '@/assets/templates/shell-pod.yaml?raw'
import { useIdentityState } from '@/composables/useIdentityState'
import { useUserScopedKey } from '@/composables/useUserScopedKey'
import { useIdentity } from '@/composables/useIdentity'

const STORAGE_KEY = 'vorp:yaml-templates'
const ORDER_KEY = 'vorp:yaml-templates-order'
/** Per built-in: the person's edited content (absent = original). */
const BUILTIN_MODIFIED_KEYS = {
  node: 'vorp:default-template-modified', // the original key: no migration
  shell: 'vorp:shell-template-modified',
} as const
/** Base of the per-user key of the explicit built-in mode. */
const BUILTIN_MODE_KEY = 'vorp:debug-pod-mode'

// Valid macro numbers (2-9, 0-1 reserved for hardcoded macros)
export const MACRO_NUMBERS = [2, 3, 4, 5, 6, 7, 8, 9] as const
export type MacroNumber = (typeof MACRO_NUMBERS)[number]

// Built-in templates' macro number (hardcoded, cannot be changed)
export const DEFAULT_MACRO_NUMBER = 1 as const
export type DefaultMacroNumber = typeof DEFAULT_MACRO_NUMBER

// All macro numbers (user + default)
export type AllMacroNumbers = MacroNumber | DefaultMacroNumber

/** Which built-in template macro slot 1 deploys. */
export type BuiltinMode = 'node' | 'shell'
export const BUILTIN_MODES: readonly BuiltinMode[] = ['node', 'shell']

// Size limits
export const MAX_TEMPLATE_SIZE_BYTES = 512 * 1024 // 512 KB
export const MAX_TOTAL_TEMPLATES_SIZE_BYTES = 3 * 1024 * 1024 // 3 MB

// Get content size in bytes (UTF-8)
export function getContentSizeBytes(content: string): number {
  return new TextEncoder().encode(content).length
}

export interface YamlTemplate {
  shortName: string      // Max 2 words — unique identifier and display label
  content: string
  description?: string
  macroNumber?: AllMacroNumbers  // 1-9 or undefined
  isDefault?: boolean    // true for the built-in templates
}

// Built-in template definitions (immutable originals)
const BUILTIN_ORIGINALS: Readonly<Record<BuiltinMode, Readonly<YamlTemplate>>> = {
  node: {
    shortName: 'debugPod',
    description: 'Node debug pod: privileged, host access, cluster-admin kubectl',
    content: debugPodContent,
    macroNumber: DEFAULT_MACRO_NUMBER,
    isDefault: true,
  },
  shell: {
    shortName: 'shellPod',
    description: 'Shell pod in the selected namespace: kubectl and network tools, no host access',
    content: shellPodContent,
    macroNumber: DEFAULT_MACRO_NUMBER,
    isDefault: true,
  },
}

/** Built-in mode of a short name (exact match), or null for a user template. */
function builtinModeOf(shortName: string): BuiltinMode | null {
  for (const mode of BUILTIN_MODES) {
    if (BUILTIN_ORIGINALS[mode].shortName === shortName) return mode
  }
  return null
}

/** True when a name collides with a built-in one (case-insensitive). */
function collidesWithBuiltin(shortName: string | undefined, mode: BuiltinMode): boolean {
  return shortName?.toLowerCase() === BUILTIN_ORIGINALS[mode].shortName.toLowerCase()
}

export const useYamlTemplatesStore = defineStore('yamlTemplates', () => {
  // Templates array (user templates only)
  const templates = ref<YamlTemplate[]>([])

  // Built-in templates (content can be modified, but not deleted/renamed)
  const builtins = ref<Record<BuiltinMode, YamlTemplate>>({
    node: { ...BUILTIN_ORIGINALS.node },
    shell: { ...BUILTIN_ORIGINALS.shell },
  })

  // User-defined order for templates without macroNumber
  const otherTemplatesOrder = ref<string[]>([])

  // ── Built-in mode ─────────────────────────────────────────────
  // Created once with the store (not inside a computed): each call builds its
  // own computeds and watchers.
  const identity = useIdentityState()
  const facts = useIdentity()
  const modeKey = useUserScopedKey(BUILTIN_MODE_KEY)

  /** The person's explicit choice; null = never chosen (or identity unknown). */
  const explicitMode = ref<BuiltinMode | null>(null)

  watch(modeKey, (key) => {
    explicitMode.value = null
    if (!key) return
    try {
      const stored = localStorage.getItem(key)
      if (stored === 'node' || stored === 'shell') explicitMode.value = stored
    } catch {
      // Storage unavailable: no stored choice.
    }
  }, { immediate: true })

  /** Mode slot 1 follows: the explicit choice, else the default. */
  const effectiveBuiltinMode = computed<BuiltinMode>(() => {
    if (explicitMode.value) return explicitMode.value
    if (identity.value === 'unknown') return 'shell'
    if (identity.value === 'anonymous') return 'node' // one anonymous person administers it all
    return facts.value.isAdmin === true ? 'node' : 'shell'
  })

  /** Whether an explicit choice can be stored now (the identity is known). */
  const canSetBuiltinMode = computed<boolean>(() => modeKey.value !== null)

  /**
   * Store the person's explicit mode. Refused (false) while the identity is
   * unknown: there is no key to store it under yet.
   */
  function setBuiltinMode(mode: BuiltinMode): boolean {
    const key = modeKey.value
    if (!key) return false
    explicitMode.value = mode
    try {
      localStorage.setItem(key, mode)
    } catch {
      // Storage unavailable: the choice lasts until a reload.
    }
    return true
  }

  /** The built-in template macro slot 1 deploys: the one of the effective mode. */
  const macroBuiltin = computed<YamlTemplate>(() => builtins.value[effectiveBuiltinMode.value])

  /** The built-in template of `mode` (with the person's edits). */
  function getBuiltin(mode: BuiltinMode): YamlTemplate {
    return builtins.value[mode]
  }

  /** The mode of a built-in template's short name; null for a user template. */
  function getBuiltinMode(shortName: string): BuiltinMode | null {
    return builtinModeOf(shortName)
  }
  // ── End built-in mode ────────────────────────────────────────────────

  /** Next free `shellPod-N` for a user template that took a built-in name. */
  function freeName(base: string, taken: Set<string>): string {
    let n = 1
    while (taken.has(`${base}-${n}`.toLowerCase())) n++
    return `${base}-${n}`
  }

  // The stored parts, each under its own key; null = not decided yet: nothing is read or
  // written. They were shared by everyone of a browser before, and a person's templates
  // are work they would miss: the first user named takes them over.
  const keys = {
    templates: useUserScopedKey(STORAGE_KEY, { adoptShared: true }),
    order: useUserScopedKey(ORDER_KEY, { adoptShared: true }),
    node: useUserScopedKey(BUILTIN_MODIFIED_KEYS.node, { adoptShared: true }),
    shell: useUserScopedKey(BUILTIN_MODIFIED_KEYS.shell, { adoptShared: true }),
  }
  type Part = keyof typeof keys

  function read(part: Part): string | null {
    const key = keys[part].value
    return key ? localStorage.getItem(key) : null
  }

  /** Stores a part; null removes it. */
  function store(part: Part, value: string | null): void {
    const key = keys[part].value
    if (!key) return
    try {
      if (value === null) localStorage.removeItem(key)
      else localStorage.setItem(key, value)
    } catch (e) {
      console.error(`[YamlTemplatesStore] Failed to save (${part}):`, e)
    }
  }

  // Load from localStorage
  function load(): void {
    // What was saved while the keys were not decided is this user's.
    const early = { templates: templates.value, order: otherTemplatesOrder.value }
    try {
      const renamed = new Map<string, string>()
      const stored = read('templates')
      if (stored) {
        const parsed = JSON.parse(stored) as YamlTemplate[]
        // A user template named like the Node built-in is dropped (as since
        // the first built-in); one named like the Shell built-in predates it
        // and is renamed instead, keeping its content and macro.
        const kept = parsed.filter((t) => !collidesWithBuiltin(t.shortName, 'node'))
        const taken = new Set(kept.map((t) => t.shortName?.toLowerCase()))
        taken.add(BUILTIN_ORIGINALS.shell.shortName.toLowerCase())
        templates.value = kept.map((t) => {
          if (!collidesWithBuiltin(t.shortName, 'shell')) return t
          const name = freeName(BUILTIN_ORIGINALS.shell.shortName, taken)
          taken.add(name.toLowerCase())
          renamed.set(t.shortName, name)
          return { ...t, shortName: name }
        })
        if (renamed.size > 0) save()
      }

      // Load modified built-in content (if the user has customized it)
      for (const mode of BUILTIN_MODES) {
        const modified = read(mode)
        if (modified) {
          builtins.value[mode] = { ...BUILTIN_ORIGINALS[mode], content: modified }
        } else if (isBuiltinModified(builtins.value[mode].shortName)) {
          saveBuiltinContent(mode)
        }
      }

      // Load user-defined order for non-macro templates
      const savedOrder = read('order')
      if (savedOrder) {
        const parsed = (JSON.parse(savedOrder) as string[]).map((s) => renamed.get(s) ?? s)
        // Filter out shortNames that no longer exist in templates
        const known = new Set(templates.value.map((t) => t.shortName))
        otherTemplatesOrder.value = parsed.filter((s) => known.has(s))
        if (renamed.size > 0) saveOrder()
      }

      if (early.templates.length > 0) {
        const added = early.templates.filter((t) => !templates.value.some((s) => s.shortName.toLowerCase() === t.shortName.toLowerCase()))
        const macros = new Set(templates.value.map((t) => t.macroNumber))
        templates.value.push(...added.map((t) => (macros.has(t.macroNumber) ? { ...t, macroNumber: undefined } : t)))
        otherTemplatesOrder.value.push(...early.order.filter((s) => added.some((t) => t.shortName === s)))
        save()
        saveOrder()
      }
    } catch (e) {
      console.error('[YamlTemplatesStore] Failed to load:', e)
    }
  }

  // Save a built-in template's modified content to localStorage
  function saveBuiltinContent(mode: BuiltinMode): void {
    const { content } = builtins.value[mode]
    store(mode, content === BUILTIN_ORIGINALS[mode].content ? null : content)
  }

  // Save to localStorage
  function save(): void {
    store('templates', JSON.stringify(templates.value))
  }

  // Save order to localStorage
  function saveOrder(): void {
    store('order', JSON.stringify(otherTemplatesOrder.value))
  }

  // Set user-defined order for non-macro templates
  function setOtherTemplatesOrder(order: string[]): void {
    otherTemplatesOrder.value = order
    saveOrder()
  }

  // Validate short name (max 2 words)
  function isValidShortName(shortName: string): boolean {
    const trimmed = shortName.trim()
    if (!trimmed) return false
    const words = trimmed.split(/\s+/).filter((w) => w.length > 0)
    return words.length >= 1 && words.length <= 2
  }

  // Size validation helpers (internal)
  function isWithinSizeLimit(content: string): boolean {
    return getContentSizeBytes(content) <= MAX_TEMPLATE_SIZE_BYTES
  }

  function wouldExceedTotalLimit(newContentSize: number, excludeShortName?: string): boolean {
    // Calculate current total, optionally excluding a template (for updates)
    let currentTotal = 0
    for (const mode of BUILTIN_MODES) {
      if (builtins.value[mode].shortName !== excludeShortName) {
        currentTotal += getContentSizeBytes(builtins.value[mode].content)
      }
    }
    for (const t of templates.value) {
      if (t.shortName !== excludeShortName) {
        currentTotal += getContentSizeBytes(t.content)
      }
    }
    return currentTotal + newContentSize > MAX_TOTAL_TEMPLATES_SIZE_BYTES
  }

  // Check for duplicate short name (case-insensitive, including built-in templates)
  function isDuplicateShortName(shortName: string, excludeShortName?: string): boolean {
    const lower = shortName.trim().toLowerCase()
    const excluded = excludeShortName?.toLowerCase()
    for (const mode of BUILTIN_MODES) {
      const builtinLower = builtins.value[mode].shortName.toLowerCase()
      if (lower === builtinLower) return excluded !== builtinLower
    }
    // Check against user templates
    return templates.value.some((t) =>
      t.shortName.toLowerCase() === lower &&
      t.shortName.toLowerCase() !== excluded
    )
  }

  // Get template by short name (checks built-in templates first)
  function getByShortName(shortName: string): YamlTemplate | undefined {
    const mode = builtinModeOf(shortName)
    if (mode) return builtins.value[mode]
    return templates.value.find((t) => t.shortName === shortName)
  }

  // Add template (returns false if duplicate, invalid, or exceeds size limits)
  function add(shortName: string, content: string, description?: string): boolean {
    if (!isValidShortName(shortName)) return false
    if (isDuplicateShortName(shortName)) return false
    if (!isWithinSizeLimit(content)) return false // Single template limit
    if (wouldExceedTotalLimit(getContentSizeBytes(content))) return false // Total limit

    templates.value.push({
      shortName: shortName.trim(),
      content,
      description: description?.trim() || undefined,
    })
    save()
    // Append to order (new templates without macro go to OTHER section at end)
    otherTemplatesOrder.value.push(shortName.trim())
    saveOrder()
    return true
  }

  // Remove template by short name (built-in templates cannot be removed)
  function remove(shortName: string): void {
    if (builtinModeOf(shortName)) {
      console.warn('[YamlTemplatesStore] Cannot remove a built-in template')
      return
    }
    const index = templates.value.findIndex((t) => t.shortName === shortName)
    if (index !== -1) {
      templates.value.splice(index, 1)
      save()
    }
    // Remove from order array as well
    const orderIndex = otherTemplatesOrder.value.indexOf(shortName)
    if (orderIndex !== -1) {
      otherTemplatesOrder.value.splice(orderIndex, 1)
      saveOrder()
    }
  }

  // Assign macro number to template (removes from previous owner if already taken)
  // Built-in templates' macro cannot be changed
  function assignMacro(shortName: string, num: MacroNumber): void {
    if (builtinModeOf(shortName)) {
      console.warn('[YamlTemplatesStore] Cannot change the macro of a built-in template')
      return
    }
    // Remove macro from any template that currently has it
    const existing = templates.value.find((t) => t.macroNumber === num)
    if (existing) {
      existing.macroNumber = undefined
    }

    // Assign to target template
    const target = templates.value.find((t) => t.shortName === shortName)
    if (target) {
      target.macroNumber = num
    }

    save()

    // Remove from otherTemplatesOrder (template moves to MACROS section)
    const orderIdx = otherTemplatesOrder.value.indexOf(shortName)
    if (orderIdx !== -1) {
      otherTemplatesOrder.value.splice(orderIdx, 1)
      saveOrder()
    }
  }

  // Clear macro assignment from template (built-in templates' macro cannot be cleared)
  function clearMacro(shortName: string): void {
    if (builtinModeOf(shortName)) {
      console.warn('[YamlTemplatesStore] Cannot clear the macro of a built-in template')
      return
    }
    const template = templates.value.find((t) => t.shortName === shortName)
    if (template) {
      template.macroNumber = undefined
      save()

      // Add back to otherTemplatesOrder (template returns to OTHER section)
      if (!otherTemplatesOrder.value.includes(shortName)) {
        otherTemplatesOrder.value.push(shortName)
        saveOrder()
      }
    }
  }

  // Get template by macro number (slot 1 = the built-in of the mode)
  function getByMacroNumber(num: number): YamlTemplate | undefined {
    if (num === DEFAULT_MACRO_NUMBER) {
      return macroBuiltin.value
    }
    return templates.value.find((t) => t.macroNumber === num)
  }

  // Get shortName of template that owns a macro number
  function getMacroOwnerShortName(num: number): string | undefined {
    if (num === DEFAULT_MACRO_NUMBER) {
      return macroBuiltin.value.shortName
    }
    return templates.value.find((t) => t.macroNumber === num)?.shortName
  }

  // Update template (built-in templates cannot be renamed)
  function update(
    oldShortName: string,
    newShortName: string,
    description?: string
  ): boolean {
    if (builtinModeOf(oldShortName)) {
      console.warn('[YamlTemplatesStore] Cannot rename a built-in template')
      return false
    }
    // Validate new values
    if (!isValidShortName(newShortName)) return false

    // Check for duplicate (excluding current template)
    if (oldShortName !== newShortName && isDuplicateShortName(newShortName)) return false

    const template = templates.value.find((t) => t.shortName === oldShortName)
    if (!template) return false

    template.shortName = newShortName.trim()
    template.description = description?.trim() || undefined
    save()
    return true
  }

  // Update template content only (works for built-in and user templates)
  function updateContent(shortName: string, content: string): boolean {
    if (!isWithinSizeLimit(content)) return false // Single template limit
    // Check total limit (excluding current template's old size)
    if (wouldExceedTotalLimit(getContentSizeBytes(content), shortName)) return false

    // Handle built-in templates
    const mode = builtinModeOf(shortName)
    if (mode) {
      builtins.value[mode] = { ...builtins.value[mode], content }
      saveBuiltinContent(mode)
      return true
    }
    // Handle user templates
    const template = templates.value.find((t) => t.shortName === shortName)
    if (!template) return false

    template.content = content
    save()
    return true
  }

  // Restore a built-in template to its original content
  function restoreDefaultTemplate(shortName: string): void {
    const mode = builtinModeOf(shortName)
    if (!mode) return
    builtins.value[mode] = { ...BUILTIN_ORIGINALS[mode] }
    saveBuiltinContent(mode)
  }

  // Get the original content of a built-in template ('' for a user template)
  function getDefaultTemplateOriginalContent(shortName: string): string {
    const mode = builtinModeOf(shortName)
    return mode ? BUILTIN_ORIGINALS[mode].content : ''
  }

  // Check if a template is a built-in template
  function isDefaultTemplate(shortName: string): boolean {
    return builtinModeOf(shortName) !== null
  }

  // Check whether a built-in template's content differs from its original
  function isBuiltinModified(shortName: string): boolean {
    const mode = builtinModeOf(shortName)
    return mode !== null && builtins.value[mode].content !== BUILTIN_ORIGINALS[mode].content
  }

  // Get index in sorted array (for scroll positioning)
  function getIndexInSorted(shortName: string): number {
    return sortedTemplates.value.findIndex((t) => t.shortName === shortName)
  }

  /** Both built-in templates, Node first. */
  const builtinTemplates = computed<YamlTemplate[]>(() =>
    BUILTIN_MODES.map((mode) => builtins.value[mode])
  )

  // Computed: built-in templates first, then user templates alphabetically
  const sortedTemplates = computed(() => {
    if (!templates.value || !Array.isArray(templates.value)) {
      return builtinTemplates.value
    }
    const userSorted = [...templates.value].sort((a, b) =>
      (a.shortName || '').toLowerCase().localeCompare((b.shortName || '').toLowerCase())
    )
    return [...builtinTemplates.value, ...userSorted]
  })

  // Computed: templates with macroNumber, sorted by number ascending
  // NOTE: the slot-1 built-in is always included here (one row, the mode's)
  const macroTemplates = computed<YamlTemplate[]>(() => {
    const withMacro = templates.value.filter((t) => t.macroNumber !== undefined)
    return [
      macroBuiltin.value,
      ...withMacro.sort((a, b) => (a.macroNumber ?? 0) - (b.macroNumber ?? 0)),
    ]
  })

  // Computed: templates without macroNumber, sorted by user-defined order
  // Unrecognized shortNames (e.g. newly added) are appended at end
  const otherTemplates = computed<YamlTemplate[]>(() => {
    const withoutMacro = templates.value.filter((t) => t.macroNumber === undefined)
    const ordered: YamlTemplate[] = []
    const remaining = new Map(withoutMacro.map((t) => [t.shortName, t]))

    for (const shortName of otherTemplatesOrder.value) {
      const t = remaining.get(shortName)
      if (t) {
        ordered.push(t)
        remaining.delete(shortName)
      }
    }
    // Append any templates not yet in order array
    for (const t of remaining.values()) {
      ordered.push(t)
    }
    return ordered
  })

  // Computed: whether the slot-1 built-in (the sidebar's MACROS row) is modified
  const isDefaultTemplateModified = computed(() => isBuiltinModified(macroBuiltin.value.shortName))

  // Computed: check if any user template has a macro assigned (2-9)
  const hasMacrosAssigned = computed(() =>
    templates.value.some((t) => t.macroNumber !== undefined)
  )

  // Template sizes for UI (sorted by size descending)
  const templateSizes = computed(() => {
    const sizes: Array<{ shortName: string; size: number; isDefault: boolean }> = []

    // Add built-in templates
    for (const t of builtinTemplates.value) {
      sizes.push({
        shortName: t.shortName,
        size: getContentSizeBytes(t.content),
        isDefault: true,
      })
    }

    // Add user templates
    for (const t of templates.value) {
      sizes.push({
        shortName: t.shortName,
        size: getContentSizeBytes(t.content),
        isDefault: false,
      })
    }

    // Sort by size descending
    return sizes.sort((a, b) => b.size - a.size)
  })

  // Total size of all templates
  const totalTemplatesSize = computed(() =>
    templateSizes.value.reduce((sum, t) => sum + t.size, 0)
  )

  // Is total limit exceeded?
  const isOverTotalLimit = computed(() =>
    totalTemplatesSize.value > MAX_TOTAL_TEMPLATES_SIZE_BYTES
  )

  watch(keys.templates, (key, previous) => {
    if (!key) return
    if (previous && previous !== key) {
      templates.value = []
      otherTemplatesOrder.value = []
      for (const mode of BUILTIN_MODES) builtins.value[mode] = { ...BUILTIN_ORIGINALS[mode] }
    }
    load()
  }, { immediate: true })

  return {
    templates,
    sortedTemplates,
    macroTemplates,
    otherTemplates,
    otherTemplatesOrder,

    // Constants
    MACRO_NUMBERS,
    DEFAULT_MACRO_NUMBER,

    // Built-in templates
    builtinTemplates,
    macroBuiltin,
    getBuiltin,
    getBuiltinMode,
    effectiveBuiltinMode,
    canSetBuiltinMode,
    setBuiltinMode,
    isDefaultTemplateModified,
    isBuiltinModified,
    hasMacrosAssigned,
    restoreDefaultTemplate,

    // Size info
    templateSizes,
    totalTemplatesSize,
    isOverTotalLimit,
    getDefaultTemplateOriginalContent,
    isDefaultTemplate,

    // Validation
    isValidShortName,
    isDuplicateShortName,

    // Getters
    getByShortName,
    getByMacroNumber,
    getMacroOwnerShortName,
    getIndexInSorted,

    // Actions
    add,
    remove,
    update,
    updateContent,
    assignMacro,
    clearMacro,
    setOtherTemplatesOrder,
  }
})
