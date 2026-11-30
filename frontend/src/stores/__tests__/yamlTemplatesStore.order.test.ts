/**
 * yamlTemplatesStore order management tests
 *
 * Covers:
 * - add() appends shortName to otherTemplatesOrder
 * - remove() removes shortName from otherTemplatesOrder
 * - setOtherTemplatesOrder() persists to localStorage
 * - load() filters out non-existent shortNames from saved order
 * - macroTemplates sorted by macroNumber asc (default first)
 * - macroTemplates always includes default template
 * - otherTemplates respects user order, appends unknowns at end
 * - otherTemplates empty when all templates have macros
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { setActivePinia, createPinia } from 'pinia'
import { useYamlTemplatesStore } from '../yamlTemplatesStore'

// Mock the YAML raw import
vi.mock('@/assets/templates/debug-pod.yaml?raw', () => ({
  default: 'apiVersion: v1\nkind: Pod\n',
}))

describe('yamlTemplatesStore — order management', () => {
  let store: ReturnType<typeof useYamlTemplatesStore>

  beforeEach(() => {
    localStorage.clear()
    store = useYamlTemplatesStore()
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('add()', () => {
    test('appends shortName to otherTemplatesOrder when no macro', () => {
      store.add('myTpl', 'content')
      expect(store.otherTemplatesOrder).toContain('myTpl')
    })

    test('appends in correct order for multiple adds', () => {
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')
      expect(store.otherTemplatesOrder).toEqual(['tplA', 'tplB'])
    })

    test('persists order to localStorage', () => {
      store.add('myTpl', 'content')
      const stored = localStorage.getItem('vorp:yaml-templates-order')
      expect(stored).not.toBeNull()
      const parsed = JSON.parse(stored!)
      expect(parsed).toContain('myTpl')
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('remove()', () => {
    test('removes shortName from otherTemplatesOrder', () => {
      store.add('myTpl', 'content')
      expect(store.otherTemplatesOrder).toContain('myTpl')

      store.remove('myTpl')
      expect(store.otherTemplatesOrder).not.toContain('myTpl')
    })

    test('does not affect order for other templates', () => {
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')

      store.remove('tplA')
      expect(store.otherTemplatesOrder).toEqual(['tplB'])
    })

    test('is a no-op for shortName not in order', () => {
      store.add('tplA', 'content A')
      store.remove('nonexistent')
      expect(store.otherTemplatesOrder).toEqual(['tplA'])
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('setOtherTemplatesOrder()', () => {
    test('updates otherTemplatesOrder', () => {
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')

      store.setOtherTemplatesOrder(['tplB', 'tplA'])
      expect(store.otherTemplatesOrder).toEqual(['tplB', 'tplA'])
    })

    test('persists to localStorage', () => {
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')
      store.setOtherTemplatesOrder(['tplB', 'tplA'])

      const stored = localStorage.getItem('vorp:yaml-templates-order')
      expect(JSON.parse(stored!)).toEqual(['tplB', 'tplA'])
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('load() order restoration', () => {
    test('filters out shortNames that no longer exist', () => {
      // Simulate saved order with stale entries
      localStorage.setItem(
        'vorp:yaml-templates-order',
        JSON.stringify(['existing', 'stale-entry'])
      )
      localStorage.setItem(
        'vorp:yaml-templates',
        JSON.stringify([{ shortName: 'existing', content: 'c' }])
      )

      setActivePinia(createPinia())
      const freshStore = useYamlTemplatesStore()

      expect(freshStore.otherTemplatesOrder).toEqual(['existing'])
      expect(freshStore.otherTemplatesOrder).not.toContain('stale-entry')
    })

    test('starts with empty order if no localStorage data', () => {
      expect(store.otherTemplatesOrder).toEqual([])
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('macroTemplates computed', () => {
    test('always includes default template first', () => {
      expect(store.macroTemplates[0].isDefault).toBe(true)
      expect(store.macroTemplates[0].macroNumber).toBe(1)
    })

    test('sorts user macro templates by macroNumber ascending', () => {
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')
      store.assignMacro('tplA', 5)
      store.assignMacro('tplB', 3)

      const macros = store.macroTemplates
      // default (1), then tplB (3), then tplA (5)
      expect(macros[0].macroNumber).toBe(1)
      expect(macros[1].macroNumber).toBe(3)
      expect(macros[2].macroNumber).toBe(5)
    })

    test('does not include templates without macroNumber (except default)', () => {
      store.add('noMacro', 'content')
      const macros = store.macroTemplates
      expect(macros.find((t) => t.shortName === 'noMacro')).toBeUndefined()
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('otherTemplates computed', () => {
    test('respects user-defined order', () => {
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')
      store.add('tplC', 'content C')

      store.setOtherTemplatesOrder(['tplC', 'tplA', 'tplB'])

      const names = store.otherTemplates.map((t) => t.shortName)
      expect(names).toEqual(['tplC', 'tplA', 'tplB'])
    })

    test('appends templates not in order at end', () => {
      store.add('tplA', 'content A')
      store.add('tplB', 'content B')
      // Only tplA in order — tplB should be appended at end
      store.setOtherTemplatesOrder(['tplA'])

      const names = store.otherTemplates.map((t) => t.shortName)
      expect(names[0]).toBe('tplA')
      expect(names[1]).toBe('tplB')
    })

    test('is empty when all user templates have macros', () => {
      store.add('tplA', 'content A')
      store.assignMacro('tplA', 2)

      expect(store.otherTemplates).toHaveLength(0)
    })

    test('excludes templates that have macroNumber', () => {
      store.add('withMacro', 'content')
      store.add('noMacro', 'content')
      store.assignMacro('withMacro', 2)

      const names = store.otherTemplates.map((t) => t.shortName)
      expect(names).toContain('noMacro')
      expect(names).not.toContain('withMacro')
    })
  })
})
