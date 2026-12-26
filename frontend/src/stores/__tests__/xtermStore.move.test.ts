/**
 * xtermStore.move.test.ts — the size a terminal tells its shell when it is
 * opened, and when it moves to another place.
 *
 * The dock panel slides open, so the place a terminal moves to grows for a
 * while. The shell redraws its prompt on every change of width: a width of a
 * few columns on the way costs the lines above the prompt.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'

interface Size { cols: number; rows: number }

const page = vi.hoisted(() => ({
  /** What fits into each container now. */
  room: new Map<HTMLElement, { cols: number; rows: number }>(),
  /** The callbacks of the live observers, by the container they watch. */
  observers: new Map<HTMLElement, () => void>(),
}))

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    options: Record<string, unknown> = {}
    unicode = { activeVersion: '6' }
    element: HTMLElement | undefined
    cols = 80
    rows = 24
    loadAddon(addon: { terminal?: unknown }) { addon.terminal = this }
    open(container: HTMLElement) {
      this.element = document.createElement('div')
      container.appendChild(this.element)
    }
    onData = () => ({ dispose: () => {} })
    onBinary = () => ({ dispose: () => {} })
    attachCustomKeyEventHandler = () => {}
  },
}))
vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    terminal!: Size & { element: HTMLElement }
    proposeDimensions() { return page.room.get(this.terminal.element.parentElement!) }
    fit() { Object.assign(this.terminal, this.proposeDimensions()) }
  },
}))
vi.mock('@xterm/addon-web-links', () => ({ WebLinksAddon: class {} }))
vi.mock('@xterm/addon-clipboard', () => ({ ClipboardAddon: class {} }))
vi.mock('@xterm/addon-unicode11', () => ({ Unicode11Addon: class {} }))

class PageResizeObserver {
  private watched: HTMLElement | null = null
  constructor(private readonly callback: () => void) {}
  observe(container: HTMLElement) {
    this.watched = container
    page.observers.set(container, this.callback)
  }
  disconnect() { if (this.watched) page.observers.delete(this.watched) }
  unobserve() {}
}

import { useXtermStore } from '../xtermStore'

const BOTTOM: Size = { cols: 226, rows: 14 }
const RIGHT: Size = { cols: 75, rows: 57 }

function place(size: Size): HTMLElement {
  const container = document.createElement('div')
  page.room.set(container, size)
  return container
}

function resize(container: HTMLElement, size: Size) {
  page.room.set(container, size)
  page.observers.get(container)?.()
}

describe('the size a terminal tells its shell', () => {
  let told: Size[]
  const callbacks = { onResize: (cols: number, rows: number) => { told.push({ cols, rows }) } }

  beforeEach(() => {
    vi.useFakeTimers()
    vi.stubGlobal('ResizeObserver', PageResizeObserver)
    vi.spyOn(console, 'log').mockImplementation(() => {})
    setActivePinia(createPinia())
    page.room.clear()
    page.observers.clear()
    told = []
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.restoreAllMocks()
  })

  it('is known at once when it opens: the session starts with it', () => {
    const store = useXtermStore()
    store.attach('tab', place(BOTTOM), callbacks)
    expect(told).toEqual([BOTTOM])
    expect(store.getSize('tab')).toEqual(BOTTOM)
  })

  it('changes once when it moves, however the new place grows', () => {
    const store = useXtermStore()
    store.attach('tab', place(BOTTOM), callbacks)
    vi.advanceTimersByTime(2000)
    store.detach('tab')
    told = []

    const right = place({ cols: 2, rows: 57 })
    store.attach('tab', right, callbacks)
    for (const cols of [2, 14, 40, 66, 75]) {
      resize(right, { cols, rows: 57 })
      vi.advanceTimersByTime(16)
    }
    expect(told).toEqual([])
    expect(store.getSize('tab')).toEqual(BOTTOM)

    vi.advanceTimersByTime(2000)
    expect(told).toEqual([RIGHT])
  })

  it('changes once also when a new session starts in it on the way', () => {
    const store = useXtermStore()
    store.attach('tab', place(BOTTOM), callbacks)
    vi.advanceTimersByTime(2000)
    store.detach('tab')
    told = []

    // The panel shows the old output at once, and attaches the terminal again
    // for the new session once it has read the pod.
    const right = place({ cols: 2, rows: 57 })
    store.attach('tab', right, callbacks)
    resize(right, { cols: 14, rows: 57 })
    vi.advanceTimersByTime(50)
    store.attach('tab', right, callbacks)
    resize(right, RIGHT)
    vi.advanceTimersByTime(50)
    expect(told).toEqual([])

    vi.advanceTimersByTime(2000)
    expect(told).toEqual([RIGHT])
  })

  it('is not measured on the way by the place it has just left', () => {
    const store = useXtermStore()
    store.attach('tab', place(BOTTOM), callbacks)
    store.detach('tab') // at once: the first place still has fits to come
    told = []

    const right = place({ cols: 14, rows: 57 })
    store.attach('tab', right, callbacks)
    vi.advanceTimersByTime(60)
    expect(told).toEqual([])

    resize(right, RIGHT)
    vi.advanceTimersByTime(2000)
    expect(told).toEqual([RIGHT])
  })

  it('stays as it is when the new place has the same', () => {
    const store = useXtermStore()
    store.attach('tab', place(BOTTOM), callbacks)
    vi.advanceTimersByTime(2000)
    store.detach('tab')
    told = []

    const other = place(BOTTOM)
    store.attach('tab', other, callbacks)
    resize(other, BOTTOM)
    vi.advanceTimersByTime(2000)
    expect(told).toEqual([])
  })
})
