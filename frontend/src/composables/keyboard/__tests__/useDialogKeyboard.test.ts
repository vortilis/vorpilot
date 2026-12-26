/**
 * useDialogKeyboard.test.ts - Unit tests for useDialogKeyboard composable.
 *
 * Tests focus on the internal behaviors:
 * 1. Enter always calls onConfirm (including from text inputs)
 * 2. Arrow keys pass through only for ARROW_KEY_INPUT_TYPES inputs (radio included)
 * 3. Arrow keys are blocked for checkbox, button, and body
 * 4. Escape always calls onCancel
 *
 * Does NOT test the keyboard manager layer registration internals.
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { ref } from 'vue'

// ─────────────────────────────────────────────────────────────────────────
// Mock useKeyboardManager - capture the registered handler for direct testing
// ─────────────────────────────────────────────────────────────────────────

type KeyHandler = (event: KeyboardEvent, context: object) => boolean | void

let capturedHandler: KeyHandler | null = null
const mockUnregisterLayer = vi.fn()

vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({
    registerLayer: (layer: { handlers: Map<string, KeyHandler> }) => {
      capturedHandler = layer.handlers.get('*') ?? null
    },
    unregisterLayer: mockUnregisterLayer,
  }),
}))

// Mock Vue lifecycle hooks that require an active component instance.
// The composable uses onUnmounted for cleanup; in tests we suppress the warning
// by providing a no-op implementation. watch() behavior is preserved via the
// real Vue reactivity runtime.
vi.mock('vue', async () => {
  const actual = await vi.importActual<typeof import('vue')>('vue')
  return {
    ...actual,
    onUnmounted: vi.fn(), // suppress "no active component instance" warning
  }
})

// Import AFTER mock to ensure mock is applied
import { useDialogKeyboard } from '../useDialogKeyboard'

// ─────────────────────────────────────────────────────────────────────────
// Test helpers
// ─────────────────────────────────────────────────────────────────────────

/**
 * Focus a DOM element and ensure document.activeElement is updated.
 * Element is appended to body so happy-dom tracks focus.
 */
function focusElement(el: HTMLElement): void {
  document.body.appendChild(el)
  el.focus()
}

/**
 * Fire a key event through the captured handler.
 * Returns the handler's boolean return value.
 */
function fireKey(key: string): boolean {
  if (!capturedHandler) throw new Error('No handler registered - did you call useDialogKeyboard with open=true?')
  const event = new KeyboardEvent('keydown', { key, bubbles: true })
  return capturedHandler(event, { isInputFocused: false }) as boolean
}

/**
 * Set up useDialogKeyboard with open=true and capture the handler.
 * Returns spy functions for onConfirm and onCancel.
 */
function setupDialog() {
  capturedHandler = null
  const onConfirm = vi.fn()
  const onCancel = vi.fn()
  useDialogKeyboard({
    open: ref(true),
    onCancel,
    onConfirm,
  })
  return { onConfirm, onCancel }
}

// ─────────────────────────────────────────────────────────────────────────
// Setup / Teardown
// ─────────────────────────────────────────────────────────────────────────

beforeEach(() => {
  capturedHandler = null
  mockUnregisterLayer.mockClear()
  document.body.innerHTML = ''
})

afterEach(() => {
  document.body.innerHTML = ''
})

// ─────────────────────────────────────────────────────────────────────────
// Group 1: Enter key behavior - BUG-2 fix
// Enter must call onConfirm from ANY focused element
// ─────────────────────────────────────────────────────────────────────────

describe('Enter key behavior', () => {
  test('Enter from body (no input focused) -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    // body is default activeElement
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from input[type=text] -> onConfirm called (BUG-2 fix)', () => {
    const { onConfirm } = setupDialog()
    const input = document.createElement('input')
    input.type = 'text'
    focusElement(input)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from input[type=number] -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    const input = document.createElement('input')
    input.type = 'number'
    focusElement(input)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from input[type=email] -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    const input = document.createElement('input')
    input.type = 'email'
    focusElement(input)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from input[type=search] -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    const input = document.createElement('input')
    input.type = 'search'
    focusElement(input)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from input[type=tel] -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    const input = document.createElement('input')
    input.type = 'tel'
    focusElement(input)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from input[type=password] -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    const input = document.createElement('input')
    input.type = 'password'
    focusElement(input)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from input[type=date] -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    const input = document.createElement('input')
    input.type = 'date'
    focusElement(input)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from textarea -> passed through (newline, not confirm)', () => {
    // Textarea Enter must insert newlines, not submit the form.
    // useDialogKeyboard returns false when activeElement is TEXTAREA so the
    // event propagates to the textarea's native handler.
    const { onConfirm } = setupDialog()
    const textarea = document.createElement('textarea')
    focusElement(textarea)
    const result = fireKey('Enter')
    expect(onConfirm).not.toHaveBeenCalled()
    expect(result).toBe(false)
  })

  test('Enter from input[type=checkbox] -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    const input = document.createElement('input')
    input.type = 'checkbox'
    focusElement(input)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter from button -> onConfirm called', () => {
    const { onConfirm } = setupDialog()
    const button = document.createElement('button')
    focusElement(button)
    fireKey('Enter')
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('Enter always consumed (returns true)', () => {
    setupDialog()
    const result = fireKey('Enter')
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Group 2: Arrow key target detection (isArrowKeyTarget behavior)
// Pass-through (return false) for inputs that own arrow keys
// Block (return true) for everything else
// ─────────────────────────────────────────────────────────────────────────

describe('Arrow key target detection', () => {
  test('ArrowLeft from input[type=text] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'text'
    focusElement(input)
    expect(fireKey('ArrowLeft')).toBe(false)
  })

  test('ArrowRight from input[type=number] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'number'
    focusElement(input)
    expect(fireKey('ArrowRight')).toBe(false)
  })

  test('ArrowLeft from input[type=search] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'search'
    focusElement(input)
    expect(fireKey('ArrowLeft')).toBe(false)
  })

  test('ArrowLeft from textarea -> passed through (return false)', () => {
    setupDialog()
    const textarea = document.createElement('textarea')
    focusElement(textarea)
    expect(fireKey('ArrowLeft')).toBe(false)
  })

  test('ArrowLeft from select -> passed through (return false)', () => {
    setupDialog()
    const select = document.createElement('select')
    focusElement(select)
    expect(fireKey('ArrowLeft')).toBe(false)
  })

  test('ArrowLeft from contenteditable div -> passed through (return false)', () => {
    setupDialog()
    const div = document.createElement('div')
    div.setAttribute('contenteditable', 'true')
    div.tabIndex = 0
    focusElement(div)
    expect(fireKey('ArrowLeft')).toBe(false)
  })

  test('ArrowLeft from input[type=radio] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'radio'
    focusElement(input)
    expect(fireKey('ArrowLeft')).toBe(false)
  })

  test('ArrowLeft from input[type=checkbox] -> blocked (return true)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'checkbox'
    focusElement(input)
    expect(fireKey('ArrowLeft')).toBe(true)
  })

  test('ArrowLeft from input[type=hidden] -> blocked (return true)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'hidden'
    // hidden inputs cannot be focused, document.activeElement stays as body
    expect(fireKey('ArrowLeft')).toBe(true)
  })

  test('ArrowLeft from button -> blocked (return true)', () => {
    setupDialog()
    const button = document.createElement('button')
    focusElement(button)
    expect(fireKey('ArrowLeft')).toBe(true)
  })

  test('ArrowLeft from body (no focused element) -> blocked (return true)', () => {
    setupDialog()
    // No element focused - activeElement is body
    expect(fireKey('ArrowLeft')).toBe(true)
  })

  test('ArrowRight also respects isArrowKeyTarget (text input passes through)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'text'
    focusElement(input)
    expect(fireKey('ArrowRight')).toBe(false)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Group 3: Escape behavior
// Always calls onCancel, always consumed
// ─────────────────────────────────────────────────────────────────────────

describe('Escape key behavior', () => {
  test('Escape from body -> onCancel called', () => {
    const { onCancel } = setupDialog()
    fireKey('Escape')
    expect(onCancel).toHaveBeenCalledOnce()
  })

  test('Escape from text input -> onCancel called', () => {
    const { onCancel } = setupDialog()
    const input = document.createElement('input')
    input.type = 'text'
    focusElement(input)
    fireKey('Escape')
    expect(onCancel).toHaveBeenCalledOnce()
  })

  test('Escape is always consumed (return true)', () => {
    setupDialog()
    const result = fireKey('Escape')
    expect(result).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Group 4: Other keys
// Tab passes through, Space on buttons clicked, other keys blocked
// ─────────────────────────────────────────────────────────────────────────

describe('Other key behavior', () => {
  test('Tab -> passed through (return false)', () => {
    setupDialog()
    const result = fireKey('Tab')
    expect(result).toBe(false)
  })

  test('Space on focused button -> consumed (return true) and button clicked', () => {
    setupDialog()
    const button = document.createElement('button')
    const clickSpy = vi.fn()
    button.addEventListener('click', clickSpy)
    focusElement(button)
    const result = fireKey(' ')
    expect(result).toBe(true)
    expect(clickSpy).toHaveBeenCalledOnce()
  })

  test('Space on text input -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'text'
    focusElement(input)
    const result = fireKey(' ')
    expect(result).toBe(false)  // Space should pass through for typing
  })

  test('Random key F5 -> blocked (return true)', () => {
    setupDialog()
    expect(fireKey('F5')).toBe(true)
  })

  test('Delete key -> blocked (return true)', () => {
    setupDialog()
    expect(fireKey('Delete')).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Group 5: Space pass-through
// Space must pass through to textarea, text inputs, native checkbox/radio.
// Space on a button still triggers .click() and is consumed.
// ─────────────────────────────────────────────────────────────────────────

describe('Space key pass-through', () => {
  test('Space in textarea -> passed through (return false)', () => {
    setupDialog()
    const textarea = document.createElement('textarea')
    focusElement(textarea)
    expect(fireKey(' ')).toBe(false)
  })

  test('Space in input[type=text] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'text'
    focusElement(input)
    expect(fireKey(' ')).toBe(false)
  })

  test('Space in input[type=search] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'search'
    focusElement(input)
    expect(fireKey(' ')).toBe(false)
  })

  test('Space in input[type=email] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'email'
    focusElement(input)
    expect(fireKey(' ')).toBe(false)
  })

  test('Space in input[type=checkbox] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'checkbox'
    focusElement(input)
    expect(fireKey(' ')).toBe(false)
  })

  test('Space in input[type=radio] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'radio'
    focusElement(input)
    expect(fireKey(' ')).toBe(false)
  })

  test('Space on button -> clicked and consumed (return true)', () => {
    setupDialog()
    const button = document.createElement('button')
    const clickSpy = vi.fn()
    button.addEventListener('click', clickSpy)
    focusElement(button)
    const result = fireKey(' ')
    expect(result).toBe(true)
    expect(clickSpy).toHaveBeenCalledOnce()
  })

  test('Space with no focused element (body) -> consumed (return true)', () => {
    setupDialog()
    // document.activeElement is body - no special pass-through
    expect(fireKey(' ')).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Group 6: ArrowUp/Down pass-through
// ArrowUp and ArrowDown must route through isArrowKeyTarget() like Left/Right.
// ─────────────────────────────────────────────────────────────────────────

describe('ArrowUp/Down pass-through', () => {
  test('ArrowUp in textarea -> passed through (return false)', () => {
    setupDialog()
    const textarea = document.createElement('textarea')
    focusElement(textarea)
    expect(fireKey('ArrowUp')).toBe(false)
  })

  test('ArrowDown in textarea -> passed through (return false)', () => {
    setupDialog()
    const textarea = document.createElement('textarea')
    focusElement(textarea)
    expect(fireKey('ArrowDown')).toBe(false)
  })

  test('ArrowUp in input[type=number] -> passed through (return false)', () => {
    setupDialog()
    const input = document.createElement('input')
    input.type = 'number'
    focusElement(input)
    expect(fireKey('ArrowUp')).toBe(false)
  })

  test('ArrowDown in select -> passed through (return false)', () => {
    setupDialog()
    const select = document.createElement('select')
    focusElement(select)
    expect(fireKey('ArrowDown')).toBe(false)
  })

  test('ArrowUp on body (no focused element) -> blocked (return true)', () => {
    setupDialog()
    expect(fireKey('ArrowUp')).toBe(true)
  })

  test('ArrowDown on body (no focused element) -> blocked (return true)', () => {
    setupDialog()
    expect(fireKey('ArrowDown')).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Group 7: reka-ui RadioGroup arrow navigation
// button[role=radio] must be recognized as an arrow-key target.
// ─────────────────────────────────────────────────────────────────────────

describe('reka-ui RadioGroup arrow navigation', () => {
  test('ArrowUp on button[role=radio] -> passed through (return false)', () => {
    setupDialog()
    const button = document.createElement('button')
    button.setAttribute('role', 'radio')
    focusElement(button)
    expect(fireKey('ArrowUp')).toBe(false)
  })

  test('ArrowDown on button[role=radio] -> passed through (return false)', () => {
    setupDialog()
    const button = document.createElement('button')
    button.setAttribute('role', 'radio')
    focusElement(button)
    expect(fireKey('ArrowDown')).toBe(false)
  })

  test('ArrowLeft on button[role=radio] -> passed through (return false)', () => {
    setupDialog()
    const button = document.createElement('button')
    button.setAttribute('role', 'radio')
    focusElement(button)
    expect(fireKey('ArrowLeft')).toBe(false)
  })

  test('button WITHOUT role -> still blocked (return true)', () => {
    setupDialog()
    const button = document.createElement('button')
    // No role attribute - plain button, arrows should be blocked
    focusElement(button)
    expect(fireKey('ArrowUp')).toBe(true)
  })
})

// ─────────────────────────────────────────────────────────────────────────
// Group: menus and buttons inside the dialog body
// ─────────────────────────────────────────────────────────────────────────

describe('menus and buttons inside the dialog', () => {
  function menuItem(): HTMLElement {
    const menu = document.createElement('div')
    menu.setAttribute('role', 'menu')
    const item = document.createElement('div')
    item.setAttribute('role', 'menuitem')
    item.tabIndex = -1
    menu.appendChild(item)
    document.body.appendChild(menu)
    item.focus()
    return item
  }

  test('an open menu gets every key: Escape does not cancel, Enter does not confirm', () => {
    const { onConfirm, onCancel } = setupDialog()
    menuItem()
    for (const key of ['Escape', 'Enter', 'ArrowDown', 'a']) expect(fireKey(key)).toBe('pass')
    expect(onCancel).not.toHaveBeenCalled()
    expect(onConfirm).not.toHaveBeenCalled()
  })

  test("enterOnFocusedButton 'click': Enter on a plain button presses it, not the primary action", () => {
    capturedHandler = null
    const onConfirm = vi.fn()
    useDialogKeyboard({ open: ref(true), onCancel: vi.fn(), onConfirm, enterOnFocusedButton: 'click' })
    focusElement(document.createElement('button'))
    expect(fireKey('Enter')).toBe('pass')
    expect(onConfirm).not.toHaveBeenCalled()

    // A text input still confirms.
    focusElement(document.createElement('input'))
    expect(fireKey('Enter')).toBe(true)
    expect(onConfirm).toHaveBeenCalledOnce()
  })

  test('data-own-enter: Enter presses that button in any dialog', () => {
    capturedHandler = null
    const onConfirm = vi.fn()
    useDialogKeyboard({ open: ref(true), onCancel: vi.fn(), onConfirm })
    const line = document.createElement('button')
    line.setAttribute('data-own-enter', '')
    focusElement(line)
    expect(fireKey('Enter')).toBe('pass')
    expect(onConfirm).not.toHaveBeenCalled()
  })
})
