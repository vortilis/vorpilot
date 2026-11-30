/**
 * TemplateSidebar component tests
 *
 * Covers:
 * - renders MACROS section only when macroTemplates has items
 * - renders OTHER section only when otherTemplates has items
 * - renders empty state when both sections empty
 * - emits 'apply-template' on row click
 * - emits 'reorder' on drop with correct fromIndex/toIndex
 * - scrollToTemplate() finds element by data-template attribute
 * - onUnmounted removes document listeners (no memory leak)
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { setActivePinia, createPinia } from 'pinia'
import TemplateSidebar from '../TemplateSidebar.vue'
import type { YamlTemplate } from '@/stores/yamlTemplatesStore'

// Mock UI components to avoid dependency complexity in unit tests
vi.mock('@/components/ui/button', () => ({
  Button: { template: '<button><slot /></button>' },
}))
vi.mock('@/components/ui/dropdown-menu', () => ({
  DropdownMenu: { template: '<div><slot /></div>' },
  DropdownMenuTrigger: { template: '<div><slot /></div>' },
  DropdownMenuContent: { template: '<div><slot /></div>' },
  DropdownMenuItem: { template: '<div @click="$emit(\'click\')"><slot /></div>', emits: ['click'] },
}))
vi.mock('@/components/ui/tooltip', () => ({
  Tooltip: { template: '<div><slot /></div>' },
  TooltipTrigger: { template: '<div><slot /></div>' },
  TooltipContent: { template: '<div><slot /></div>' },
}))

const DEFAULT_TEMPLATE: YamlTemplate = {
  shortName: 'debugPod',
  content: 'apiVersion: v1\nkind: Pod',
  macroNumber: 1,
  isDefault: true,
}

const USER_MACRO_TEMPLATE: YamlTemplate = {
  shortName: 'myDeploy',
  content: 'apiVersion: apps/v1',
  macroNumber: 2,
}

const OTHER_TEMPLATE_A: YamlTemplate = {
  shortName: 'tplA',
  content: 'content A',
}

const OTHER_TEMPLATE_B: YamlTemplate = {
  shortName: 'tplB',
  content: 'content B',
}

function createWrapper(props?: Partial<InstanceType<typeof TemplateSidebar>['$props']>) {
  return mount(TemplateSidebar, {
    props: {
      macroTemplates: [DEFAULT_TEMPLATE],
      otherTemplates: [],
      activeTemplateShortName: null,
      isDefaultTemplateModified: false,
      sidebarWidth: 160,
      altKey: '⌥',
      builtinMode: 'node',
      canSetBuiltinMode: true,
      ...props,
    },
  })
}

describe('TemplateSidebar', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('MACROS section', () => {
    test('renders MACROS section label when macroTemplates has items', () => {
      const wrapper = createWrapper({ macroTemplates: [DEFAULT_TEMPLATE] })
      expect(wrapper.text()).toContain('MACROS')
    })

    test('does not render MACROS section when macroTemplates is empty', () => {
      const wrapper = createWrapper({ macroTemplates: [] })
      expect(wrapper.text()).not.toContain('MACROS')
    })

    test('renders macro template rows with data-template attribute', () => {
      const wrapper = createWrapper({ macroTemplates: [DEFAULT_TEMPLATE] })
      const row = wrapper.find('[data-template="debugPod"]')
      expect(row.exists()).toBe(true)
    })

    test('renders macro number hint with altKey', () => {
      const wrapper = createWrapper({
        macroTemplates: [DEFAULT_TEMPLATE],
        altKey: '⌥',
      })
      expect(wrapper.text()).toContain('⌥1')
    })

    test('shows modified dot when isDefaultTemplateModified is true', () => {
      const wrapper = createWrapper({
        macroTemplates: [DEFAULT_TEMPLATE],
        isDefaultTemplateModified: true,
      })
      expect(wrapper.find('.template-sidebar__modified-dot').exists()).toBe(true)
    })

    test('does not show modified dot when isDefaultTemplateModified is false', () => {
      const wrapper = createWrapper({
        macroTemplates: [DEFAULT_TEMPLATE],
        isDefaultTemplateModified: false,
      })
      expect(wrapper.find('.template-sidebar__modified-dot').exists()).toBe(false)
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('OTHER section', () => {
    test('renders OTHER section label when otherTemplates has items', () => {
      const wrapper = createWrapper({ otherTemplates: [OTHER_TEMPLATE_A] })
      expect(wrapper.text()).toContain('OTHER')
    })

    test('does not render OTHER section when otherTemplates is empty', () => {
      const wrapper = createWrapper({ otherTemplates: [] })
      expect(wrapper.text()).not.toContain('OTHER')
    })

    test('renders other template rows', () => {
      const wrapper = createWrapper({ otherTemplates: [OTHER_TEMPLATE_A] })
      const row = wrapper.find('[data-template="tplA"]')
      expect(row.exists()).toBe(true)
    })

    test('marks other rows as draggable', () => {
      const wrapper = createWrapper({ otherTemplates: [OTHER_TEMPLATE_A] })
      const row = wrapper.find('[data-template="tplA"]')
      expect(row.attributes('draggable')).toBe('true')
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('empty state', () => {
    test('renders empty state when both sections empty', () => {
      const wrapper = createWrapper({ macroTemplates: [], otherTemplates: [] })
      expect(wrapper.text()).toContain('No templates yet')
    })

    test('does not render empty state when macroTemplates has items', () => {
      const wrapper = createWrapper({ macroTemplates: [DEFAULT_TEMPLATE] })
      expect(wrapper.text()).not.toContain('No templates yet')
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('events', () => {
    test('emits apply-template when macro row is clicked', async () => {
      const wrapper = createWrapper({ macroTemplates: [DEFAULT_TEMPLATE] })
      const row = wrapper.find('[data-template="debugPod"]')
      await row.trigger('click')
      expect(wrapper.emitted('apply-template')).toBeTruthy()
      expect(wrapper.emitted('apply-template')![0]).toEqual([DEFAULT_TEMPLATE])
    })

    test('emits apply-template when other row is clicked', async () => {
      const wrapper = createWrapper({ otherTemplates: [OTHER_TEMPLATE_A] })
      const row = wrapper.find('[data-template="tplA"]')
      await row.trigger('click')
      expect(wrapper.emitted('apply-template')).toBeTruthy()
      expect(wrapper.emitted('apply-template')![0]).toEqual([OTHER_TEMPLATE_A])
    })

    test('emits resize during drag with calculated width', async () => {
      const wrapper = createWrapper({ sidebarWidth: 160 })
      const handle = wrapper.find('.template-sidebar__resize-handle')

      // Start resize at clientX = 200
      await handle.trigger('mousedown', { clientX: 200 })

      // Simulate mousemove on document (delta = +40 → width = 200)
      const mousemoveEvent = new MouseEvent('mousemove', { clientX: 240 })
      document.dispatchEvent(mousemoveEvent)

      expect(wrapper.emitted('resize')).toBeTruthy()
      expect(wrapper.emitted('resize')![0]).toEqual([200])

      // Cleanup: trigger mouseup
      document.dispatchEvent(new MouseEvent('mouseup'))
    })

    test('emits reorder with correct fromIndex and toIndex on drop', async () => {
      const wrapper = createWrapper({ otherTemplates: [OTHER_TEMPLATE_A, OTHER_TEMPLATE_B] })
      const rows = wrapper.findAll('[draggable="true"]')

      // Drag from index 0, drop to index 1
      await rows[0].trigger('dragstart', {
        dataTransfer: { effectAllowed: '', setData: vi.fn() },
      })
      await rows[1].trigger('dragover')
      await rows[1].trigger('drop')

      expect(wrapper.emitted('reorder')).toBeTruthy()
      expect(wrapper.emitted('reorder')![0]).toEqual([0, 1])
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('active state', () => {
    test('applies active class to active template row', () => {
      const wrapper = createWrapper({
        macroTemplates: [DEFAULT_TEMPLATE],
        activeTemplateShortName: 'debugPod',
      })
      const row = wrapper.find('[data-template="debugPod"]')
      expect(row.classes()).toContain('template-sidebar__row--active')
    })

    test('does not apply active class to non-active template row', () => {
      const wrapper = createWrapper({
        macroTemplates: [DEFAULT_TEMPLATE, USER_MACRO_TEMPLATE],
        activeTemplateShortName: 'debugPod',
      })
      const row = wrapper.find('[data-template="myDeploy"]')
      expect(row.classes()).not.toContain('template-sidebar__row--active')
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('scrollToTemplate()', () => {
    test('scrolls to element with matching data-template attribute', () => {
      const wrapper = createWrapper({ macroTemplates: [DEFAULT_TEMPLATE] })

      // Mock scrollIntoView
      const mockScrollIntoView = vi.fn()
      const row = wrapper.find('[data-template="debugPod"]').element
      row.scrollIntoView = mockScrollIntoView

      const component = wrapper.vm as unknown as { scrollToTemplate: (s: string) => void }
      component.scrollToTemplate('debugPod')

      expect(mockScrollIntoView).toHaveBeenCalledWith({
        block: 'nearest',
        behavior: 'smooth',
      })
    })

    test('does not throw when template not found', () => {
      const wrapper = createWrapper()
      const component = wrapper.vm as unknown as { scrollToTemplate: (s: string) => void }
      expect(() => component.scrollToTemplate('nonexistent')).not.toThrow()
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('memory cleanup', () => {
    test('removes document event listeners on unmount', () => {
      const removeSpy = vi.spyOn(document, 'removeEventListener')
      const wrapper = createWrapper()

      wrapper.unmount()

      expect(removeSpy).toHaveBeenCalledWith('mousemove', expect.any(Function))
      expect(removeSpy).toHaveBeenCalledWith('mouseup', expect.any(Function))

      removeSpy.mockRestore()
    })
  })

  // ─────────────────────────────────────────────────────────────────────────
  describe('built-in mode segment', () => {
    test('is shown on the built-in row only', () => {
      const wrapper = createWrapper({ macroTemplates: [DEFAULT_TEMPLATE, USER_MACRO_TEMPLATE] })
      expect(wrapper.findAll('[data-mode]').map((b) => b.attributes('data-mode'))).toEqual(['node', 'shell'])
      expect(wrapper.findAll('.template-sidebar__mode')).toHaveLength(1)
    })

    test('marks the current mode', () => {
      const wrapper = createWrapper({ builtinMode: 'shell' })
      expect(wrapper.find('[data-mode="shell"]').attributes('aria-pressed')).toBe('true')
      expect(wrapper.find('[data-mode="shell"]').classes()).toContain('template-sidebar__mode-btn--active')
      expect(wrapper.find('[data-mode="node"]').attributes('aria-pressed')).toBe('false')
    })

    test('emits set-builtin-mode, and the click does not open the template', async () => {
      const wrapper = createWrapper()
      await wrapper.find('[data-mode="shell"]').trigger('click')
      expect(wrapper.emitted('set-builtin-mode')).toEqual([['shell']])
      expect(wrapper.emitted('apply-template')).toBeUndefined()
    })

    test('is disabled while the identity is unknown', async () => {
      const wrapper = createWrapper({ canSetBuiltinMode: false })
      const shell = wrapper.find('[data-mode="shell"]')
      expect(shell.attributes('disabled')).toBeDefined()
      expect(shell.attributes('title')).toBe('Waiting for session')
      await shell.trigger('click')
      expect(wrapper.emitted('set-builtin-mode')).toBeUndefined()
    })
  })
})
