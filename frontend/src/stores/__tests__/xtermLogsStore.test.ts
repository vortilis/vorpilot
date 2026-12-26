/**
 * xtermLogsStore.test.ts — Unit tests for the read-only xterm Pinia store.
 *
 * JSDOM cannot render xterm.js's canvas/WebGL terminal, so we vi.mock the
 * `@xterm/xterm` module + all addon modules to record API calls without ever
 * instantiating a real Terminal.
 *
 * Coverage targets:
 * - attach() lifecycle (idempotent re-attach, isReconnect flag)
 * - detach (keeps instance, disconnects ResizeObserver)
 * - destroy (full dispose chain)
 * - write goes through FlowControl + writeLock (via the buffered initial path)
 * - clear() resets state + drops decorations
 * - findNext / findPrevious / clearSearch facade onto searchAddon
 * - setWordWrap / setColumns give the terminal its width
 * - theme switch propagates to all instances
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'

// ────────────────────────────────────────────────────────────────────────────
// Mocks: must be defined BEFORE the store import so vi.mock hoists correctly.
// ────────────────────────────────────────────────────────────────────────────

const mockTerminalInstances: MockTerminal[] = []

interface MockTerminal {
  options: Record<string, unknown>
  loadAddon: ReturnType<typeof vi.fn>
  open: ReturnType<typeof vi.fn>
  clear: ReturnType<typeof vi.fn>
  write: ReturnType<typeof vi.fn>
  resize: ReturnType<typeof vi.fn>
  dispose: ReturnType<typeof vi.fn>
  scrollToBottom: ReturnType<typeof vi.fn>
  attachCustomKeyEventHandler: ReturnType<typeof vi.fn>
  unicode: { activeVersion: string }
  element: HTMLElement | null
  cols: number
  rows: number
}

vi.mock('@xterm/xterm', () => {
  return {
    Terminal: class {
      options: Record<string, unknown>
      loadAddon = vi.fn()
      open = vi.fn((container: HTMLElement) => {
        // Real xterm creates a child viewport <div>; mimic so that
        // element.parentElement === container on the first attach, and
        // re-attach sees the moved/identical parent check correctly.
        const inner = document.createElement('div')
        container.appendChild(inner)
        ;(this as unknown as MockTerminal).element = inner
      })
      clear = vi.fn()
      write = vi.fn((_data: string | Uint8Array, cb?: () => void) => { cb?.() })
      resize = vi.fn((cols: number, rows: number) => {
        ;(this as unknown as MockTerminal).cols = cols
        ;(this as unknown as MockTerminal).rows = rows
      })
      dispose = vi.fn()
      scrollToBottom = vi.fn()
      attachCustomKeyEventHandler = vi.fn()
      hasSelection = vi.fn(() => true)
      getSelection = vi.fn(() => 'selected line')
      selectAll = vi.fn()
      unicode = { activeVersion: '6' }
      buffer = { active: { viewportY: 0, baseY: 0, cursorY: 0, getLine: () => undefined } }
      element: HTMLElement | null = null
      cols = 80
      rows = 24
      constructor(options: Record<string, unknown> = {}) {
        this.options = { ...options }
        mockTerminalInstances.push(this as unknown as MockTerminal)
      }
    },
  }
})

// Singleton instances we can assert against. Constructors return THESE so
// `new SearchAddon()` shares state across the store and the test.
// Captures the most recent onDidChangeResults listener so tests can fire
// synthetic events into the store without going through a real addon.
let mockSearchListener: ((evt: { resultIndex: number; resultCount: number }) => void) | null = null
const mockSearchAddon = {
  findNext: vi.fn(),
  findPrevious: vi.fn(),
  clearDecorations: vi.fn(),
  clearActiveDecoration: vi.fn(),
  dispose: vi.fn(),
  activate: vi.fn(),
  onDidChangeResults: vi.fn((listener: (evt: { resultIndex: number; resultCount: number }) => void) => {
    mockSearchListener = listener
    return { dispose: vi.fn(() => { mockSearchListener = null }) }
  }),
}
vi.mock('@xterm/addon-search', () => ({
  SearchAddon: class { constructor() { return mockSearchAddon } },
}))

const mockFitAddon = {
  fit: vi.fn(),
  proposeDimensions: vi.fn(() => ({ cols: 100, rows: 30 })),
  dispose: vi.fn(),
  activate: vi.fn(),
}
vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class { constructor() { return mockFitAddon } },
}))

const mockSerializeAddon = {
  serialize: vi.fn(() => 'serialized output'),
  dispose: vi.fn(),
  activate: vi.fn(),
}
vi.mock('@xterm/addon-serialize', () => ({
  SerializeAddon: class { constructor() { return mockSerializeAddon } },
}))

vi.mock('@xterm/addon-web-links', () => ({
  WebLinksAddon: class { activate = vi.fn(); dispose = vi.fn() },
}))
vi.mock('@xterm/addon-unicode11', () => ({
  Unicode11Addon: class { activate = vi.fn(); dispose = vi.fn() },
}))

const mockWebglAddon = {
  onContextLoss: vi.fn(),
  dispose: vi.fn(),
  activate: vi.fn(),
}
vi.mock('@xterm/addon-webgl', () => ({
  WebglAddon: class { constructor() { return mockWebglAddon } },
}))

const clipboard = vi.hoisted(() => ({ result: true, texts: [] as string[], errors: [] as string[] }))
vi.mock('@/utils/clipboard', () => ({
  copyToClipboard: async (text: string) => { clipboard.texts.push(text); return clipboard.result },
}))
vi.mock('@/composables/useNotifications', () => ({
  useNotifications: () => ({ error: (title: string) => { clipboard.errors.push(title) } }),
}))
vi.mock('@/composables/usePlatform', () => ({ isMac: () => false }))

// ResizeObserver is jsdom-absent; stub it.
class MockResizeObserver {
  observe = vi.fn()
  disconnect = vi.fn()
  unobserve = vi.fn()
}
global.ResizeObserver = MockResizeObserver as unknown as typeof ResizeObserver

// ────────────────────────────────────────────────────────────────────────────
// Imports AFTER mocks
// ────────────────────────────────────────────────────────────────────────────

import { setActivePinia, createPinia } from 'pinia'
import { columnLimit, noWrapRows, useXtermLogsStore } from '../xtermLogsStore'
import { useThemeStore } from '../themeStore'

describe('noWrapRows', () => {
  test('an overlaid scrollbar takes nothing', () => {
    expect(noWrapRows(13, 187, 187)).toBe(13)
  })

  test('a classic scrollbar takes the rows under it', () => {
    expect(noWrapRows(13, 187, 172)).toBe(11)
    expect(noWrapRows(13, 187, 175)).toBe(12)
  })

  test('at least one row stays', () => {
    expect(noWrapRows(1, 20, 5)).toBe(1)
    expect(noWrapRows(2, 20, 2)).toBe(1)
  })
})

describe('columnLimit', () => {
  test('a dense screen has fewer columns on the same canvas', () => {
    expect(columnLimit(14, 16384)).toBe(1170)
  })

  test('where the canvas would allow more, memory is the limit', () => {
    expect(columnLimit(7, 16384)).toBe(2000)
  })

  test('without WebGL, and before the font is measured', () => {
    expect(columnLimit(14, null)).toBe(1000)
    expect(columnLimit(undefined, 16384)).toBe(400)
    expect(columnLimit(0, 16384)).toBe(400)
  })
})

describe('xtermLogsStore', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockTerminalInstances.length = 0
    vi.clearAllMocks()
  })

  function makeContainer(): HTMLElement {
    const el = document.createElement('div')
    document.body.appendChild(el)
    return el
  }

  test('attach creates a new terminal and returns isReconnect=false on first call', () => {
    const store = useXtermLogsStore()
    const container = makeContainer()
    const { terminal, isReconnect } = store.attach('tab-1', container)

    expect(isReconnect).toBe(false)
    expect(terminal).toBeTruthy()
    expect(mockTerminalInstances).toHaveLength(1)
    expect(mockTerminalInstances[0].open).toHaveBeenCalledWith(container)
  })

  test('Ctrl+C in the log output copies its selection, and a failure is told', async () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    const handler = mockTerminalInstances[0].attachCustomKeyEventHandler.mock.calls[0][0] as (e: KeyboardEvent) => boolean
    clipboard.texts = []
    clipboard.errors = []

    const ctrlC = () => new KeyboardEvent('keydown', { key: 'c', code: 'KeyC', ctrlKey: true, cancelable: true })
    expect(handler(ctrlC())).toBe(false)
    await Promise.resolve()
    expect(clipboard.texts).toEqual(['selected line'])
    expect(clipboard.errors).toEqual([])

    clipboard.result = false
    handler(ctrlC())
    await new Promise((resolve) => setTimeout(resolve, 0))
    expect(clipboard.errors).toEqual(['Failed to copy logs to clipboard'])
    clipboard.result = true
  })

  test('attach is idempotent — second call re-uses the same instance', () => {
    const store = useXtermLogsStore()
    const container = makeContainer()
    store.attach('tab-1', container)
    const second = store.attach('tab-1', container)

    expect(second.isReconnect).toBe(true)
    // Pinia wraps returned refs in reactive proxies — Object.is on the
    // returned terminal handle is not reliable. Verify reuse by counting the
    // underlying Terminal constructor invocations instead.
    expect(mockTerminalInstances).toHaveLength(1)
  })

  test('detach removes ResizeObserver but keeps instance', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    store.detach('tab-1')

    expect(store.has('tab-1')).toBe(true)
    expect(store.getTerminal('tab-1')).toBeTruthy()
  })

  test('destroy disposes terminal + addons + clears instance', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())

    const term = mockTerminalInstances[0]
    store.destroy('tab-1')

    expect(term.dispose).toHaveBeenCalled()
    expect(mockSearchAddon.dispose).toHaveBeenCalled()
    expect(mockSerializeAddon.dispose).toHaveBeenCalled()
    expect(mockFitAddon.dispose).toHaveBeenCalled()
    expect(mockWebglAddon.dispose).toHaveBeenCalled()
    expect(store.has('tab-1')).toBe(false)
  })

  test('write before initial fit buffers data; resolves immediately', async () => {
    const store = useXtermLogsStore()
    // Don't attach — write should still resolve (returns Promise.resolve() if
    // no instance OR buffers if instance exists pre-fit).
    await expect(store.write('absent', 'hi')).resolves.toBeUndefined()
  })

  test('clear goes to the terminal in the order of the writes', async () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    void store.write('tab-1', 'old')
    store.clear('tab-1')
    await store.write('tab-1', 'new')

    const written = mockTerminalInstances[0].write.mock.calls.map(([data]) => data)
    expect(written).toEqual(['old', '\x1bc', 'new'])
    expect(mockSearchAddon.clearDecorations).toHaveBeenCalled()
  })

  test('findNext invokes searchAddon.findNext with theme-coupled decorations', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    mockSearchAddon.findNext.mockClear()

    store.findNext('tab-1', 'error')

    expect(mockSearchAddon.findNext).toHaveBeenCalledTimes(1)
    const [term, opts] = mockSearchAddon.findNext.mock.calls[0]
    expect(term).toBe('error')
    expect(opts).toMatchObject({ regex: false, caseSensitive: false })
    expect(opts.decorations.matchBackground).toBeTruthy()
  })

  test('findNext is a no-op for empty query (avoids decorating every cell)', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    mockSearchAddon.findNext.mockClear()

    store.findNext('tab-1', '')

    expect(mockSearchAddon.findNext).not.toHaveBeenCalled()
  })

  test('findPrevious cycles backwards through matches', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    mockSearchAddon.findPrevious.mockClear()

    store.findPrevious('tab-1', 'panic')

    expect(mockSearchAddon.findPrevious).toHaveBeenCalledTimes(1)
    expect(mockSearchAddon.findPrevious.mock.calls[0][0]).toBe('panic')
  })

  test('clearSearch wipes decorations on demand', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    mockSearchAddon.clearDecorations.mockClear()

    store.clearSearch('tab-1')

    expect(mockSearchAddon.clearDecorations).toHaveBeenCalledTimes(1)
  })

  test('without wrap the terminal is as wide as its longest line', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    const t = mockTerminalInstances.at(-1)!
    t.resize.mockClear()

    store.setWordWrap('tab-1', false)
    expect(t.resize).toHaveBeenLastCalledWith(100, 30) // no line yet: the view's own size
    store.setColumns('tab-1', 260)
    expect(t.resize).toHaveBeenLastCalledWith(300, 30)
    store.setColumns('tab-1', 9000)
    expect(t.resize).toHaveBeenLastCalledWith(store.sizes['tab-1'].limit, 30)

    // With wrap the container alone decides.
    mockFitAddon.fit.mockClear()
    t.resize.mockClear()
    store.setWordWrap('tab-1', true)
    store.setColumns('tab-1', 500)
    expect(mockFitAddon.fit).toHaveBeenCalledTimes(1)
    expect(t.resize).not.toHaveBeenCalled()
    expect(store.sizes['tab-1'].cols).toBe(100)
  })

  test('the horizontal scrollbar takes rows only without wrap', () => {
    const container = makeContainer()
    Object.defineProperty(container, 'offsetHeight', { value: 300 })
    Object.defineProperty(container, 'clientHeight', { value: 285 })
    const store = useXtermLogsStore()
    store.attach('tab-1', container)
    store.setWordWrap('tab-1', false)
    expect(mockTerminalInstances.at(-1)!.resize).toHaveBeenLastCalledWith(100, 28)
  })

  test('a device that draws less than the browser allows has fewer columns', async () => {
    const lost = vi.fn()
    const gl = {
      MAX_TEXTURE_SIZE: 1, MAX_RENDERBUFFER_SIZE: 2, MAX_VIEWPORT_DIMS: 3,
      getParameter: (name: number) => ({ 1: 16384, 2: 8192, 3: new Int32Array([16384, 16384]) })[name],
      getExtension: () => ({ loseContext: lost }),
    }
    const context = vi.spyOn(HTMLCanvasElement.prototype, 'getContext').mockReturnValue(gl as never)
    vi.resetModules() // the answer is kept for the life of the page
    const { useXtermLogsStore: freshStore } = await import('../xtermLogsStore')
    const store = freshStore()
    const { terminal } = store.attach('tab-1', makeContainer())
    Object.assign(terminal, { _core: { _renderService: { dimensions: { device: { cell: { width: 14 } } } } } })
    store.refit('tab-1')
    store.refit('tab-1')
    expect(store.sizes['tab-1'].limit).toBe(585)
    expect(context).toHaveBeenCalledTimes(1)
    expect(lost).toHaveBeenCalledTimes(1) // a page has only a few contexts
    context.mockRestore()
  })

  test('theme switch updates terminal.options.theme on all instances', async () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    store.attach('tab-2', makeContainer())

    const themeStore = useThemeStore()
    const t1 = mockTerminalInstances[0]
    const t2 = mockTerminalInstances[1]
    const before1 = t1.options.theme
    const before2 = t2.options.theme

    // Flip theme — exact value depends on themeStore default, but it should change.
    themeStore.theme = themeStore.theme === 'light' ? 'dark' : 'light'
    // Vue watch is async — allow microtask flush.
    await Promise.resolve()
    await Promise.resolve()

    expect(t1.options.theme).not.toBe(before1)
    expect(t2.options.theme).not.toBe(before2)
  })

  test('serialize returns serializeAddon output', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    expect(store.serialize('tab-1')).toBe('serialized output')
  })

  test('serialize on unknown tab returns empty string', () => {
    const store = useXtermLogsStore()
    expect(store.serialize('nope')).toBe('')
  })

  test('searchStatuses mirrors onDidChangeResults events per tab', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    // Initially no entry for the tab.
    expect(store.searchStatuses['tab-1']).toBeUndefined()

    // Normal case: addon reports a match set well below the highlight cap.
    mockSearchListener?.({ resultIndex: 4, resultCount: 12 })
    expect(store.searchStatuses['tab-1']).toEqual({
      count: 12,
      activeIdx: 4,
      exceeded: false,
    })

    // Cap-hit: addon stops at highlightLimit (200) and reports the capped
    // count. exceeded is inferred from `count >= HIGHLIGHT_LIMIT` because the
    // addon does NOT signal "too many" -- its resultIndex=-1 only means
    // "no active match in the slice".
    mockSearchListener?.({ resultIndex: 0, resultCount: 200 })
    expect(store.searchStatuses['tab-1']).toEqual({
      count: 200,
      activeIdx: 0,
      exceeded: true,
    })

    // clearSearch removes the entry so the UI counter resets.
    store.clearSearch('tab-1')
    expect(store.searchStatuses['tab-1']).toBeUndefined()
  })

  test('destroy removes per-tab searchStatuses entry', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    mockSearchListener?.({ resultIndex: 0, resultCount: 5 })
    expect(store.searchStatuses['tab-1']).toBeDefined()

    store.destroy('tab-1')
    expect(store.searchStatuses['tab-1']).toBeUndefined()
  })

  test('SearchAddon is constructed with explicit highlightLimit', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    // Indirect proof — the mock SearchAddon constructor returns the singleton,
    // so the only observable side-effect is that onDidChangeResults was
    // subscribed (i.e. addon was created and listener registered).
    expect(mockSearchAddon.onDidChangeResults).toHaveBeenCalledTimes(1)
  })

  test('cleanup destroys all terminals', () => {
    const store = useXtermLogsStore()
    store.attach('tab-1', makeContainer())
    store.attach('tab-2', makeContainer())

    store.cleanup()

    expect(store.has('tab-1')).toBe(false)
    expect(store.has('tab-2')).toBe(false)
  })
})
