/**
 * useYamlTemplates sidebar state tests
 *
 * Covers:
 * - sidebarWidth initializes from localStorage (default 160 if missing)
 * - saveSidebarWidth() clamps to [120, 280]
 * - saveSidebarWidth() writes to localStorage
 * - reorderOtherTemplates() produces correct new order array
 * - handleTemplateSaved calls scrollToTemplateFn callback
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { ref, computed } from 'vue'
import { useYamlTemplates } from '../useYamlTemplates'
import { useYamlTemplatesStore } from '@/stores/yamlTemplatesStore'

// Mock the YAML raw import
vi.mock('@/assets/templates/debug-pod.yaml?raw', () => ({
  default: 'apiVersion: v1\nkind: Pod\n',
}))

// Mock notifications
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({
    success: vi.fn(),
    error: vi.fn(),
  }),
}))

// Mock session store
vi.mock('@/stores/yamlEditorSessionStore', () => ({
  useYamlEditorSessionStore: () => ({
    clear: vi.fn(),
    save: vi.fn(),
    get: vi.fn(() => null),
  }),
}))

function createTestOptions(scrollToTemplateFn?: (shortName: string) => void) {
  const editedManifest = ref('')
  const originalManifest = ref('')
  const isYamlValid = computed(() => true)
  const setEditorValue = vi.fn()

  return {
    editedManifest,
    originalManifest,
    isYamlValid,
    setEditorValue,
    scrollToTemplateFn,
  }
}

describe('useYamlTemplates — sidebar state', () => {
  beforeEach(() => {
    localStorage.clear()
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('sidebarWidth initialization', () => {
    test('defaults to 160 when no localStorage value', () => {
      const { sidebarWidth } = useYamlTemplates(createTestOptions())
      expect(sidebarWidth.value).toBe(160)
    })

    test('reads width from localStorage if present', () => {
      localStorage.setItem('vorp:template-sidebar-width', '200')
      const { sidebarWidth } = useYamlTemplates(createTestOptions())
      expect(sidebarWidth.value).toBe(200)
    })

    test('defaults to 160 when localStorage value is invalid', () => {
      localStorage.setItem('vorp:template-sidebar-width', 'not-a-number')
      const { sidebarWidth } = useYamlTemplates(createTestOptions())
      expect(sidebarWidth.value).toBe(160)
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('saveSidebarWidth()', () => {
    test('clamps to minimum 120', () => {
      const { sidebarWidth, saveSidebarWidth } = useYamlTemplates(createTestOptions())
      saveSidebarWidth(50)
      expect(sidebarWidth.value).toBe(120)
    })

    test('clamps to maximum 280', () => {
      const { sidebarWidth, saveSidebarWidth } = useYamlTemplates(createTestOptions())
      saveSidebarWidth(500)
      expect(sidebarWidth.value).toBe(280)
    })

    test('accepts valid value within range', () => {
      const { sidebarWidth, saveSidebarWidth } = useYamlTemplates(createTestOptions())
      saveSidebarWidth(180)
      expect(sidebarWidth.value).toBe(180)
    })

    test('writes clamped value to localStorage', () => {
      const { saveSidebarWidth } = useYamlTemplates(createTestOptions())
      saveSidebarWidth(200)
      expect(localStorage.getItem('vorp:template-sidebar-width')).toBe('200')
    })

    test('writes minimum when below range', () => {
      const { saveSidebarWidth } = useYamlTemplates(createTestOptions())
      saveSidebarWidth(50)
      expect(localStorage.getItem('vorp:template-sidebar-width')).toBe('120')
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('reorderOtherTemplates()', () => {
    test('moves item from fromIndex to toIndex', () => {
      const store = useYamlTemplatesStore()
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')
      store.add('tplC', 'content C')

      const { reorderOtherTemplates } = useYamlTemplates(createTestOptions())
      // Move tplA (index 0) to index 2
      reorderOtherTemplates(0, 2)

      const names = store.otherTemplates.map((t) => t.shortName)
      expect(names[2]).toBe('tplA')
      expect(names[0]).toBe('tplB')
    })

    test('moving from last to first works', () => {
      const store = useYamlTemplatesStore()
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')

      const { reorderOtherTemplates } = useYamlTemplates(createTestOptions())
      reorderOtherTemplates(1, 0)

      const names = store.otherTemplates.map((t) => t.shortName)
      expect(names[0]).toBe('tplB')
      expect(names[1]).toBe('tplA')
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('handleTemplateSaved()', () => {
    test('calls scrollToTemplateFn callback after save', async () => {
      const store = useYamlTemplatesStore()
      store.add('newTpl', 'content')

      const scrollFn = vi.fn()
      const { handleTemplateSaved } = useYamlTemplates(createTestOptions(scrollFn))

      handleTemplateSaved('newTpl')

      // scrollToTemplateFn is called after nextTick
      await new Promise((resolve) => setTimeout(resolve, 0))
      expect(scrollFn).toHaveBeenCalledWith('newTpl')
    })

    test('does not call scrollToTemplateFn when not provided', () => {
      const store = useYamlTemplatesStore()
      store.add('newTpl', 'content')

      // No callback provided — should not throw
      const { handleTemplateSaved } = useYamlTemplates(createTestOptions())
      expect(() => handleTemplateSaved('newTpl')).not.toThrow()
    })

    test('sets activeTemplateShortName to saved template', () => {
      const store = useYamlTemplatesStore()
      store.add('newTpl', 'content: value')

      const { handleTemplateSaved, activeTemplateShortName } = useYamlTemplates(createTestOptions())
      handleTemplateSaved('newTpl')

      expect(activeTemplateShortName.value).toBe('newTpl')
    })
  })
})
