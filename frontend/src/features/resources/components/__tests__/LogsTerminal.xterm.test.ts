/**
 * LogsTerminal.xterm.test.ts — LogsTerminal with the real store and xterm's own
 * buffer: which rows the lines become, and where a reader stays when they are
 * written anew.
 *
 * Only what needs a drawn page is replaced: open() draws nothing, and the fit
 * addon answers with the size of the test's view.
 */
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { isReactive } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import type { Terminal } from '@xterm/xterm'
import type { LogEntry } from '@/services/adapters/types'
import type { LogsTerminalView } from '../../utils/logsFooter'

const view = vi.hoisted(() => ({ cols: 20, rows: 5 }))
const webgl = vi.hoisted(() => ({ works: false, lose: () => {} }))

vi.mock('@xterm/xterm/css/xterm.css', () => ({}))
vi.mock('@xterm/xterm', async (original) => {
  const { Terminal } = await original<typeof import('@xterm/xterm')>()
  return {
    Terminal: class extends Terminal {
      open(parent: HTMLElement): void {
        Object.defineProperty(this, 'element', { value: parent.appendChild(document.createElement('div')) })
      }
      select(): void {} // needs the page as well
    },
  }
})
vi.mock('@xterm/addon-webgl', () => ({
  WebglAddon: class {
    constructor() { if (!webgl.works) throw new Error('no WebGL') }
    activate() {}
    dispose() {}
    onContextLoss(lose: () => void) { webgl.lose = lose }
  },
}))
vi.mock('@xterm/addon-web-links', () => ({ WebLinksAddon: class { activate() {} dispose() {} } }))
vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    terminal!: Terminal
    activate(terminal: Terminal) { this.terminal = terminal }
    dispose() {}
    proposeDimensions() { return { ...view } }
    fit() { this.terminal.resize(view.cols, view.rows) }
  },
}))
vi.mock('@/lib/formatLog', () => ({ formatLog: (entry: LogEntry) => `${entry.message}\r\n` }))
global.ResizeObserver = class { observe() {} disconnect() {} unobserve() {} } as unknown as typeof ResizeObserver

import LogsTerminal from '../LogsTerminal.vue'
import { useXtermLogsStore } from '@/stores/xtermLogsStore'

const LIMIT = 1000 // columns without WebGL
const entry = (message: string, second = 0): LogEntry => ({
  timestamp: new Date(Date.UTC(2026, 11, 25, 10, 0, second)).toISOString(), podName: 'p', containerName: 'c', message,
})
const numbered = (from: number, to: number, text = (i: number) => `line ${i}`) =>
  Array.from({ length: to - from + 1 }, (_, i) => entry(text(from + i), from + i))

function open(props: { logs: LogEntry[]; wrapLines?: boolean; maxLines?: number }) {
  const wrapper = mount(LogsTerminal, {
    props: { tabId: 'tab', showPodName: false, showContainerName: false, wrapLines: true, ...props },
  })
  const terminal = useXtermLogsStore().getTerminal('tab')!
  const buffer = () => terminal.buffer.active
  return {
    wrapper,
    terminal,
    /** The log lines, their wrapped rows put together. */
    lines(): string[] {
      const lines: string[] = []
      for (let row = 0; row < buffer().baseY + buffer().cursorY; row++) {
        const line = buffer().getLine(row)!
        if (line.isWrapped) lines.push((lines.pop() ?? '') + line.translateToString(true))
        else lines.push(line.translateToString(true))
      }
      return lines
    },
    top: () => buffer().getLine(buffer().viewportY)!.translateToString(true),
    atBottom: () => buffer().viewportY === buffer().baseY,
    lastView: () => (wrapper.emitted('view') as [LogsTerminalView][]).at(-1)![0],
  }
}

/**
 * Lets the watchers run and xterm parse what it was given, however slow the
 * machine is: a redraw writes in several turns, each after the one before is
 * parsed, so it is over when two turns in a row have changed nothing.
 */
async function settle(): Promise<void> {
  const xterm = useXtermLogsStore()
  const terminal = xterm.getTerminal('tab')!
  await new Promise(resolve => requestAnimationFrame(resolve))
  let seen = ''
  for (let quiet = 0; quiet < 2;) {
    await new Promise(resolve => setTimeout(resolve))
    await new Promise<void>(resolve => xterm.whenWritten('tab', resolve))
    const { length, baseY, viewportY, cursorX, cursorY } = terminal.buffer.active
    const now = [terminal.cols, length, baseY, viewportY, cursorX, cursorY].join()
    quiet = now === seen ? quiet + 1 : 0
    seen = now
  }
}

/** Waits for what takes a while on its own, on a slow machine too. */
const soon = (check: () => void) => vi.waitFor(check, { timeout: 4000 })

describe('LogsTerminal on xterm', () => {
  let mounted: ReturnType<typeof open> | null = null
  beforeEach(() => {
    setActivePinia(createPinia())
    Object.assign(view, { cols: 20, rows: 5 })
    webgl.works = false
  })
  afterEach(() => {
    mounted?.wrapper.unmount()
    useXtermLogsStore().cleanup()
    mounted = null
  })

  test('without wrap one line is one row, a longer one ends with an ellipsis', async () => {
    const long = 'x'.repeat(LIMIT + 500)
    const t = mounted = open({ logs: [entry('short'), entry('y'.repeat(300)), entry(long)], wrapLines: false })
    await settle()
    expect(t.terminal.cols).toBe(LIMIT)
    expect(t.terminal.buffer.active.cursorY).toBe(3)
    expect(t.lines()).toEqual(['short', 'y'.repeat(300), `${'x'.repeat(LIMIT - 1)}…`])
    expect(t.lastView()).toMatchObject({ cut: 1, limit: LIMIT })
  })

  test('Wrap shows a cut line whole, and back', async () => {
    const long = Array.from({ length: 400 }, (_, i) => `w${i}`).join('-')
    const t = mounted = open({ logs: [entry('first'), entry(long), entry('last')], wrapLines: false })
    await settle()
    await t.wrapper.setProps({ wrapLines: true })
    await settle()
    expect(t.lines()).toEqual(['first', long, 'last'])
    expect(t.lastView().cut).toBe(0)
    await t.wrapper.setProps({ wrapLines: false })
    await settle()
    expect(t.lines()[1]).toMatch(/…$/)
    expect(t.lines()).toHaveLength(3)
  })

  test('a longer line that comes later widens the terminal', async () => {
    const logs = [entry('short')]
    const t = mounted = open({ logs, wrapLines: false })
    await settle()
    expect(t.terminal.cols).toBe(20)
    await t.wrapper.setProps({ logs: [...logs, entry('z'.repeat(130))] })
    await settle()
    expect(t.terminal.cols).toBe(150)
    expect(t.lines()).toEqual(['short', 'z'.repeat(130)])
  })

  test('the reader stays at the line when Wrap is toggled', async () => {
    const t = mounted = open({ logs: numbered(1, 60, i => `line ${i} ${'.'.repeat(i % 7 * 10)}`), wrapLines: false })
    await settle()
    t.terminal.scrollToLine(29)
    expect(t.top()).toMatch(/^line 30 /)
    for (const wrapLines of [true, false, true]) {
      await t.wrapper.setProps({ wrapLines })
      await settle()
      expect(t.top()).toMatch(/^line 30\b/)
    }
  })

  test('the reader stays when Wrap is toggled again before the first redraw is done', async () => {
    const t = mounted = open({ logs: numbered(1, 60, i => `line ${i} ${'.'.repeat(50)}`), wrapLines: false })
    await settle()
    t.terminal.scrollToLine(29)
    for (const wrapLines of [true, false, true]) await t.wrapper.setProps({ wrapLines })
    await settle()
    expect(t.top()).toMatch(/^line 30\b/)
  })

  test('the terminal gets narrow again when the long line is gone', async () => {
    const t = mounted = open({ logs: [entry('z'.repeat(130))], wrapLines: false })
    await settle()
    expect(t.terminal.cols).toBe(150)
    await t.wrapper.setProps({ logs: [entry('short')], replayKey: 1 })
    await settle()
    expect(t.terminal.cols).toBe(20)
  })

  test('the reader stays at the line when the view gets narrower and wider', async () => {
    view.cols = 60
    const t = mounted = open({ logs: numbered(1, 60, i => `line ${i} ${'.'.repeat(i % 3 * 20)}`) })
    await settle()
    t.terminal.scrollToLine(29)
    for (const cols of [20, 35, 60]) {
      view.cols = cols
      useXtermLogsStore().refit('tab')
      await settle()
      expect(t.top()).toMatch(/^line 30\b/)
    }
  })

  test('the reader near the beginning stays when the rows get many times more', async () => {
    view.cols = 100
    const t = mounted = open({ logs: numbered(1, 60, i => `line ${i} ${'.'.repeat(190)}`), maxLines: 60 })
    await settle()
    t.terminal.scrollToLine(8) // two rows each
    expect(t.top()).toMatch(/^line 5 /)
    for (const cols of [50, 9, 100]) {
      view.cols = cols
      useXtermLogsStore().refit('tab')
      await settle()
      expect(t.top()).toMatch(/^line 5\b/)
      expect(t.lines()).toHaveLength(60)
    }
  })

  // The viewport is not there without a page: this is how it behaves in one.
  test.each([['misses', -8], ['does not move', null]])('xterm %s at first after a resize', async (_name, miss) => {
    const t = mounted = open({ logs: numbered(1, 60) })
    await settle()
    t.terminal.scrollToLine(29)
    const scroll = t.terminal.scrollToLine.bind(t.terminal)
    vi.spyOn(t.terminal, 'scrollToLine').mockImplementationOnce(row => { if (miss !== null) scroll(row + miss) })
    await t.wrapper.setProps({ replayKey: 1 })
    await settle()
    expect(t.top()).toBe('line 30')
  })

  // A larger zoom: the same canvas has fewer columns.
  test('the reader stays when a lower limit cuts more lines', async () => {
    const t = mounted = open({ logs: numbered(1, 60, i => `line ${i} ${'.'.repeat(i % 5 ? 10 : 900)}`), wrapLines: false })
    await settle()
    t.terminal.scrollToLine(29)
    useXtermLogsStore().terminals.get('tab')!.webglAddon = { dispose: () => {} } as never // not measured: 400
    useXtermLogsStore().refit('tab')
    await settle()
    expect(t.terminal.cols).toBe(400)
    expect(t.lines()).toHaveLength(60)
    expect(t.top()).toMatch(/^line 30\b/)
  })

  test('a reader in the middle of a wrapped line comes back to that line', async () => {
    const t = mounted = open({ logs: numbered(1, 40, i => `line ${i} ${'.'.repeat(90)}`) })
    await settle()
    const row = Array.from({ length: 200 }, (_, i) => i)
      .find(i => t.terminal.buffer.active.getLine(i)!.translateToString().startsWith('line 12 '))!
    t.terminal.scrollToLine(row + 2)
    await t.wrapper.setProps({ wrapLines: false })
    await settle()
    expect(t.top()).toMatch(/^line 12 /)
  })

  test('at the bottom new lines are followed after a replay', async () => {
    const logs = numbered(1, 30)
    const t = mounted = open({ logs })
    await settle()
    await t.wrapper.setProps({ wrapLines: false })
    await t.wrapper.setProps({ logs: [...logs, ...numbered(31, 40)] })
    await settle()
    expect(t.atBottom()).toBe(true)
    expect(t.lines().at(-1)).toBe('line 40')
  })

  // A panel that opens is one row high for a moment. xterm then takes its own
  // correction of the position for the reader's, and no longer follows the end.
  test('a view that xterm wrongly takes for scrolled up follows the end after a replay', async () => {
    const t = mounted = open({ logs: numbered(1, 30) })
    await settle()
    const { _bufferService: state } = (t.terminal as unknown as { _core: { _bufferService: { isUserScrolling: boolean } } })._core
    state.isUserScrolling = true
    await t.wrapper.setProps({ replayKey: 1 })
    await settle()
    expect(state.isUserScrolling).toBe(false)
    expect(t.lines()).toHaveLength(30)
    expect(t.atBottom()).toBe(true)
  })

  test('what a log has switched on does not outlive a replay', async () => {
    const t = mounted = open({ logs: [entry('\x1b[31mred without an end'), entry('next')] })
    await settle()
    await t.wrapper.setProps({ logs: [entry('plain')], replayKey: 1 })
    await settle()
    expect(t.terminal.buffer.active.getLine(0)!.getCell(0)!.isFgDefault()).toBe(true)
  })

  test('after Clear a reader who had scrolled up follows new lines', async () => {
    const t = mounted = open({ logs: numbered(1, 30) })
    await settle()
    t.terminal.scrollToLine(3)
    await t.wrapper.setProps({ logs: [], replayKey: 1 })
    await t.wrapper.setProps({ logs: numbered(31, 50), replayKey: 1 })
    await settle()
    expect(t.lines()).toHaveLength(20)
    expect(t.atBottom()).toBe(true)
  })

  test('more lines loaded: the reader stays, the older ones are above', async () => {
    // Copies of the lines, all of one moment: only the text tells them apart.
    const lines = (from: number) => numbered(from, 60).map(({ message }) => entry(message))
    const t = mounted = open({ logs: lines(41), maxLines: 20 })
    await settle()
    t.terminal.scrollToLine(0)
    expect(t.top()).toBe('line 41')
    await t.wrapper.setProps({ logs: lines(1), maxLines: 60, replayKey: 1 })
    await settle()
    expect(t.lines()).toHaveLength(60)
    expect(t.top()).toBe('line 41')
  })

  test('the line at the top is gone: the first later one takes its place', async () => {
    const t = mounted = open({ logs: numbered(1, 40) })
    await settle()
    t.terminal.scrollToLine(9)
    const filtered = numbered(1, 40).filter((_, i) => i % 3 === 0) // 1, 4, 7, 10, 13…
    await t.wrapper.setProps({ logs: filtered.filter(e => e.message !== 'line 10'), replayKey: 1 })
    await settle()
    expect(t.top()).toBe('line 13')
  })

  test('text on its way to the terminal does not come after a clear', async () => {
    const t = mounted = open({ logs: numbered(1, 10) })
    // Not settled in between: every write is still waiting to be parsed.
    for (let i = 0; i < 4; i++) await t.wrapper.setProps({ replayKey: i + 1, wrapLines: i % 2 === 0 })
    await settle()
    expect(t.lines()).toEqual(numbered(1, 10).map(e => e.message))
  })

  test('the whole buffer can be scrolled to, wrapped or not', async () => {
    const logs = numbered(1, 300, i => `line ${i} ${'.'.repeat(190)}`) // ten rows each
    const t = mounted = open({ logs, maxLines: 300 })
    await settle()
    expect(t.lines()).toHaveLength(300)
    expect(t.lines()[0]).toMatch(/^line 1 /)
    expect(t.lastView().held).toBeNull()
    await t.wrapper.setProps({ wrapLines: false })
    await settle()
    expect(t.lines()).toHaveLength(300)
    // No more rows than lines are kept: without wrap each has a full width.
    expect(t.terminal.options.scrollback).toBe(300)
  })

  test('a narrower view with wrap keeps the oldest line', async () => {
    const t = mounted = open({ logs: numbered(1, 300, i => `line ${i} ${'.'.repeat(60)}`), maxLines: 300 })
    await settle()
    view.cols = 8
    useXtermLogsStore().refit('tab')
    await settle()
    expect(t.lines()).toHaveLength(300)
    expect(t.lines()[0]).toMatch(/^line 1 /)
  })

  test('what does not fit into the rows is said', async () => {
    const logs = numbered(1, 400, i => `line ${i} ${'.'.repeat(1990)}`) // about 100 rows each
    const t = mounted = open({ logs, maxLines: 400 })
    await soon(() => expect(t.lastView().held).not.toBeNull())
    const { held } = t.lastView()
    expect(held).toBe(t.lines().length - (t.lines()[0].startsWith('line') ? 0 : 1))
    expect(held).toBeLessThan(400)
    expect(held).toBeGreaterThan(290)
  })

  test('another width when not everything fits: as many lines as then fit', async () => {
    const logs = numbered(1, 400, i => `line ${i} ${'.'.repeat(1190)}`)
    const t = mounted = open({ logs, maxLines: 400 }) // 60 rows each: they fit
    await soon(() => expect(t.lines()).toHaveLength(400))
    expect(t.lastView().held).toBeNull()
    const resize = (cols: number) => {
      view.cols = cols
      useXtermLogsStore().refit('tab')
    }
    resize(10) // 120 rows each
    await soon(() => expect(t.lastView().held).toBeGreaterThan(240))
    expect(t.lastView().held).toBeLessThan(260)
    resize(40)
    await soon(() => expect(t.lastView().held).toBeNull())
    await soon(() => expect(t.lines()).toHaveLength(400))
  })

  test('back to the first width after the rows have reached their limit', async () => {
    const line = (i: number) => `line ${i} ${'.'.repeat(1990)}`
    view.cols = 40
    const first = numbered(1, 3, line)
    const t = mounted = open({ logs: first, maxLines: 400 })
    await soon(() => expect(t.lines()).toHaveLength(3))
    const resize = (cols: number) => {
      view.cols = cols
      useXtermLogsStore().refit('tab')
    }
    resize(20) // fits as it is
    await settle()
    await t.wrapper.setProps({ logs: [...first, ...numbered(4, 400, line)] })
    await soon(() => expect(t.lastView().held).not.toBeNull())
    resize(40)
    await soon(() => expect(t.lines()).toHaveLength(400))
    expect(t.lastView().held).toBeNull()
  })

  test('a progress bar takes the rows of every drawing', async () => {
    const bar = Array.from({ length: 40 }, (_, i) => `${i}% ${'#'.repeat(30)}`).join('\r')
    const t = mounted = open({ logs: numbered(1, 100, i => `line ${i} ${bar}`), maxLines: 100 })
    await settle()
    expect(t.lines()[0]).toMatch(/^line 1 /)
  })

  test('a report of an earlier write does not come after a later one', async () => {
    const t = mounted = open({ logs: numbered(1, 400, i => `line ${i} ${'.'.repeat(1990)}`), maxLines: 400 })
    await t.wrapper.setProps({ logs: numbered(1, 3), replayKey: 1 })
    await settle()
    await settle()
    expect(t.lines()).toHaveLength(3)
    expect(t.lastView().held).toBeNull()
  })

  test('an open search is highlighted again after a replay', async () => {
    const t = mounted = open({ logs: numbered(1, 12, i => `line ${i} error`) })
    await settle()
    const highlight = vi.spyOn(t.terminal, 'registerDecoration')
    useXtermLogsStore().findNext('tab', 'error')
    expect(highlight.mock.calls.length).toBeGreaterThanOrEqual(12)
    highlight.mockClear()
    await t.wrapper.setProps({ wrapLines: false })
    // The addon waits 200 ms after the last write.
    await soon(() => expect(highlight.mock.calls.length).toBeGreaterThanOrEqual(12))
  })

  test('xterm does not work through Vue proxies', () => {
    mounted = open({ logs: [] })
    expect(isReactive(useXtermLogsStore().getTerminal('tab'))).toBe(false)
    expect(isReactive(useXtermLogsStore().terminals.get('tab'))).toBe(false)
  })

  test('another limit: lines cut for the old one are written anew', async () => {
    webgl.works = true // the font is not measured here, so the limit is 400
    const t = mounted = open({ logs: [entry('x'.repeat(600))], wrapLines: false })
    await new Promise(resolve => setTimeout(resolve, 1050)) // the last fit of attach()
    expect(t.lastView()).toMatchObject({ cut: 1, limit: 400 })
    webgl.lose()
    await settle()
    expect(t.lastView()).toMatchObject({ cut: 0, limit: LIMIT })
    expect(t.lines()).toEqual(['x'.repeat(600)])
  })
})
