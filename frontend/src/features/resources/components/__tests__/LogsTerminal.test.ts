/**
 * LogsTerminal.test.ts — Component-level test for the read-only xterm wrapper.
 *
 * Strategy: mock `@/stores/xtermLogsStore` so the test never imports real
 * xterm.js (JSDOM/happy-dom cannot render canvas/WebGL). The mock store
 * records every call (attach/detach/write/clear/setWordWrap/findNext/
 * findPrevious/clearSearch/scrollToBottom/serialize) so we can assert the
 * wrapper's contract.
 *
 * Also mock the xterm CSS import — Vite handles `?css` natively but vitest
 * needs an explicit stub to avoid "Unknown file extension .css" errors when
 * running via happy-dom.
 *
 * Coverage targets:
 * - mount calls attach() + replays existing logs (isReconnect=false branch)
 * - mount on a terminal that is there already clears it and replays
 * - onUnmounted triggers detach()
 * - prop change (logs grows) writes the delta only
 * - prop change (logs shrinks → pod/filter switch) triggers clear + replay
 * - wrapLines prop change calls setWordWrap
 * - exposed clear() resets the identity cursor
 *
 * What the lines look like in the terminal, and where the reader stays, is in
 * LogsTerminal.xterm.test.ts, with xterm's own buffer.
 */
import { describe, test, expect, beforeEach, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { defineComponent, h, KeepAlive, ref } from 'vue'
import { setActivePinia, createPinia } from 'pinia'
import type { LogEntry } from '@/services/adapters/types'

// ────────────────────────────────────────────────────────────────────────────
// Mock the xterm CSS import (no-op) — vitest doesn't strip CSS imports.
// ────────────────────────────────────────────────────────────────────────────
vi.mock('@xterm/xterm/css/xterm.css', () => ({}))

// ────────────────────────────────────────────────────────────────────────────
// Mock the store. We return a `useXtermLogsStore` factory that yields the
// same singleton on every call so tests can grab references to its spies.
// ────────────────────────────────────────────────────────────────────────────

interface MockStore {
  attach: ReturnType<typeof vi.fn>
  detach: ReturnType<typeof vi.fn>
  scrollToBottom: ReturnType<typeof vi.fn>
  clear: ReturnType<typeof vi.fn>
  write: ReturnType<typeof vi.fn>
  setWordWrap: ReturnType<typeof vi.fn>
  findNext: ReturnType<typeof vi.fn>
  findPrevious: ReturnType<typeof vi.fn>
  clearSearch: ReturnType<typeof vi.fn>
  serialize: ReturnType<typeof vi.fn>
  getTerminal: ReturnType<typeof vi.fn>
  copySelection: ReturnType<typeof vi.fn>
  sizes: Record<string, { cols: number; limit: number }>
  setColumns: ReturnType<typeof vi.fn>
  setScrollback: ReturnType<typeof vi.fn>
  refit: ReturnType<typeof vi.fn>
  whenWritten: ReturnType<typeof vi.fn>
  linesHeld: ReturnType<typeof vi.fn>
  linesFromTop: ReturnType<typeof vi.fn>
  scrollToLine: ReturnType<typeof vi.fn>
}

let mockStore: MockStore

vi.mock('@/stores/xtermLogsStore', () => ({
  useXtermLogsStore: () => mockStore,
}))

const density = ref(2)
vi.mock('@vueuse/core', async (original) => ({
  ...await original<typeof import('@vueuse/core')>(),
  useDevicePixelRatio: () => ({ pixelRatio: density }),
}))

// Avoid touching the real formatLog module — we don't care about formatting
// in this test, only that write() receives a non-empty string per log entry.
vi.mock('@/lib/formatLog', () => ({
  formatLog: (entry: LogEntry) => `${entry.message}\r\n`,
}))

// Import AFTER mocks so the component picks them up.
import LogsTerminal from '@/features/resources/components/LogsTerminal.vue'

// ────────────────────────────────────────────────────────────────────────────
// Helpers
// ────────────────────────────────────────────────────────────────────────────

function makeEntry(message: string, ts = '2026-05-20T10:00:00Z'): LogEntry {
  return {
    timestamp: ts,
    podName: 'pod-1',
    containerName: 'main',
    stream: 'stdout',
    message,
  }
}

function freshMockStore(opts: { isReconnect?: boolean } = {}): MockStore {
  return {
    attach: vi.fn(() => ({
      isReconnect: opts.isReconnect ?? false,
      terminal: {},
    })),
    detach: vi.fn(),
    scrollToBottom: vi.fn(),
    clear: vi.fn(),
    write: vi.fn(() => Promise.resolve()),
    setWordWrap: vi.fn(),
    findNext: vi.fn(),
    findPrevious: vi.fn(),
    clearSearch: vi.fn(),
    serialize: vi.fn(() => 'serialized'),
    getTerminal: vi.fn(() => ({ getSelection: () => 'selected line' })),
    copySelection: vi.fn(async () => {}),
    sizes: { 'tab-1': { cols: 80, limit: 1000 } },
    setColumns: vi.fn(),
    setScrollback: vi.fn(),
    refit: vi.fn(),
    whenWritten: vi.fn(),
    linesHeld: vi.fn(() => 0),
    linesFromTop: vi.fn(() => null),
    scrollToLine: vi.fn(),
  }
}

function defaultProps(overrides: Partial<Record<string, unknown>> = {}) {
  return {
    tabId: 'tab-1',
    logs: [] as LogEntry[],
    showPodName: false,
    showContainerName: false,
    wrapLines: false,
    ...overrides,
  }
}

// ────────────────────────────────────────────────────────────────────────────
// Tests
// ────────────────────────────────────────────────────────────────────────────

describe('LogsTerminal', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    mockStore = freshMockStore()
  })

  test('the wrapper may shrink below the terminal it holds', () => {
    // A flex item without min-height 0 stays as tall as the terminal: the
    // terminal gets no new height and the bottom lines are cut off.
    const wrapper = mount(LogsTerminal, { props: defaultProps() })
    expect(wrapper.find('.logs-terminal-wrapper').classes()).toContain('min-h-0')
    wrapper.unmount()
  })

  test('onMounted calls attach() with tabId and replays initial logs', async () => {
    const logs = [makeEntry('line-1'), makeEntry('line-2')]
    const wrapper = mount(LogsTerminal, { props: defaultProps({ logs }) })
    await flushPromises()

    expect(mockStore.attach).toHaveBeenCalledTimes(1)
    expect(mockStore.attach.mock.calls[0][0]).toBe('tab-1')
    // First positional arg after tabId is the container element.
    expect(mockStore.attach.mock.calls[0][1]).toBeInstanceOf(HTMLElement)

    // Initial replay batches all entries into ONE write call (joined). This
    // is critical for live tailing: one-await-per-line would starve the
    // macrotask queue (setTimeout-based batching upstream) on large initial
    // backfills, freezing flushLogs until the loop drained.
    expect(mockStore.write).toHaveBeenCalledTimes(1)
    expect(mockStore.write).toHaveBeenCalledWith('tab-1', 'line-1\r\nline-2\r\n')

    // (Initial scrollToBottom dropped along with the autoScroll prop --
    // xterm scrolls to bottom by itself when content lands while the
    // viewport is already at the bottom, which it is on first mount.)

    wrapper.unmount()
  })

  test('a terminal kept from an earlier mount is cleared and written anew', async () => {
    // A collapsed bottom panel unmounts the component and keeps the terminal,
    // with the lines of a stream that is over.
    mockStore = freshMockStore({ isReconnect: true })
    const logs = [makeEntry('line-1'), makeEntry('line-2')]
    const wrapper = mount(LogsTerminal, { props: defaultProps({ logs }) })
    await flushPromises()

    expect(mockStore.attach).toHaveBeenCalledTimes(1)
    expect(mockStore.clear).toHaveBeenCalledTimes(1)
    expect(mockStore.write).toHaveBeenCalledWith('tab-1', 'line-1\r\nline-2\r\n')
    expect(mockStore.setWordWrap).toHaveBeenCalledWith('tab-1', false)

    wrapper.unmount()
  })

  test('a screen of another density: the terminal is fitted again', async () => {
    const wrapper = mount(LogsTerminal, { props: defaultProps() })
    await flushPromises()
    vi.useFakeTimers()
    density.value = 1
    await flushPromises()
    vi.advanceTimersByTime(150)
    vi.useRealTimers()
    expect(mockStore.refit).toHaveBeenCalledWith('tab-1')
    wrapper.unmount()
  })

  test('a tab shown again gets its terminal attached again', async () => {
    const shown = ref(true)
    const wrapper = mount(defineComponent({
      setup: () => () => h(KeepAlive, () => (shown.value ? h(LogsTerminal, defaultProps()) : null)),
    }))
    await flushPromises()
    expect(mockStore.attach).toHaveBeenCalledTimes(1)

    shown.value = false
    await flushPromises()
    expect(mockStore.detach).toHaveBeenCalledTimes(1)
    mockStore.clear.mockClear()

    shown.value = true
    await flushPromises()
    expect(mockStore.attach).toHaveBeenCalledTimes(2)
    expect(mockStore.clear).not.toHaveBeenCalled() // the scrollback is intact

    wrapper.unmount()
  })

  test('onUnmounted calls detach()', async () => {
    const wrapper = mount(LogsTerminal, { props: defaultProps() })
    await flushPromises()
    expect(mockStore.detach).not.toHaveBeenCalled()

    wrapper.unmount()
    expect(mockStore.detach).toHaveBeenCalledWith('tab-1')
  })

  test('appending logs writes only the new tail (delta watcher)', async () => {
    const logs = [makeEntry('line-1')]
    const wrapper = mount(LogsTerminal, { props: defaultProps({ logs }) })
    await flushPromises()

    expect(mockStore.write).toHaveBeenCalledTimes(1) // initial replay

    // Append two more entries via prop update.
    await wrapper.setProps({
      logs: [...logs, makeEntry('line-2'), makeEntry('line-3')],
    })
    await flushPromises()

    // Delta batch is one write call with the two new lines joined; line-1
    // is not re-sent.
    expect(mockStore.write).toHaveBeenCalledTimes(2)
    expect(mockStore.write).toHaveBeenNthCalledWith(2, 'tab-1', 'line-2\r\nline-3\r\n')

    wrapper.unmount()
  })

  test('ring-buffer roll-off at maxLines writes new tail (regression: identity cursor)', async () => {
    // useResourceLogs trims via slice(-N) when it hits maxLines, so the
    // array length stays pinned at the cap while contents shift forward.
    // A numeric lastWrittenIndex would report "length unchanged, no delta"
    // and freeze live tailing the moment the buffer filled. The identity
    // cursor (lastIndexOf on the previous tail entry) must survive the trim
    // and write the new entries that fell off the back.
    const a = makeEntry('a-1')
    const b = makeEntry('b-2')
    const c = makeEntry('c-3')
    // Start with a 3-entry "full" buffer.
    const wrapper = mount(LogsTerminal, { props: defaultProps({ logs: [a, b, c] }) })
    await flushPromises()

    expect(mockStore.write).toHaveBeenCalledTimes(1) // initial replay
    mockStore.write.mockClear()
    mockStore.clear.mockClear()

    // Simulate a flushLogs step that appends 2 new entries and trims the
    // oldest two to keep length at 3 -- length is unchanged (3 == 3) but the
    // contents shifted: a/b are gone, c is now the head, d/e are the tail.
    const d = makeEntry('d-4')
    const e = makeEntry('e-5')
    await wrapper.setProps({ logs: [c, d, e] })
    await flushPromises()

    // Identity cursor pointed at `c` (last entry from the previous batch);
    // lastIndexOf finds it at index 0, so the delta is slice(1) = [d, e].
    expect(mockStore.write).toHaveBeenCalledTimes(1)
    expect(mockStore.write).toHaveBeenCalledWith('tab-1', 'd-4\r\ne-5\r\n')
    // The trim did NOT trigger clear(): `c` still lives in the new window.
    expect(mockStore.clear).not.toHaveBeenCalled()

    wrapper.unmount()
  })

  test('ring-buffer roll-off past the last-written cursor triggers clear + replay', async () => {
    // If the entire previous batch falls off the trim window (slow renderer,
    // huge incoming bursts) the cursor entry is no longer present in the new
    // array. The watcher must clear xterm and replay the whole new window,
    // not silently emit a wrong-offset slice.
    const a = makeEntry('a-1')
    const b = makeEntry('b-2')
    const wrapper = mount(LogsTerminal, { props: defaultProps({ logs: [a, b] }) })
    await flushPromises()

    expect(mockStore.write).toHaveBeenCalledTimes(1)
    mockStore.clear.mockClear()
    mockStore.write.mockClear()

    // Both a and b rolled off; new window has only fresh entries.
    const x = makeEntry('x-1')
    const y = makeEntry('y-2')
    await wrapper.setProps({ logs: [x, y] })
    await flushPromises()

    expect(mockStore.clear).toHaveBeenCalledWith('tab-1')
    expect(mockStore.write).toHaveBeenCalledTimes(1)
    expect(mockStore.write).toHaveBeenCalledWith('tab-1', 'x-1\r\ny-2\r\n')

    wrapper.unmount()
  })

  // In-place push regression test removed alongside the `deep: true` watcher
  // option. The contract is now: useResourceLogs.flushLogs MUST reassign
  // `logs.value` (concat + optional slice). Deep traversal was dominating
  // frame time on 1000+ entry buffers, so the shallow watcher is intentional.
  // useResourceLogs.test.ts pins the reassignment behaviour upstream.

  test('shrinking logs triggers clear() + full replay (pod/filter switch)', async () => {
    const logs = [makeEntry('old-1'), makeEntry('old-2'), makeEntry('old-3')]
    const wrapper = mount(LogsTerminal, { props: defaultProps({ logs }) })
    await flushPromises()

    // Initial replay is one batched write.
    expect(mockStore.write).toHaveBeenCalledTimes(1)
    mockStore.clear.mockClear()
    mockStore.write.mockClear()

    // New, shorter buffer (e.g. pod switch resets the array).
    await wrapper.setProps({ logs: [makeEntry('new-1')] })
    await flushPromises()

    expect(mockStore.clear).toHaveBeenCalledWith('tab-1')
    expect(mockStore.write).toHaveBeenCalledTimes(1)
    expect(mockStore.write).toHaveBeenCalledWith('tab-1', 'new-1\r\n')

    wrapper.unmount()
  })

  // highlightPattern / filterMode tests removed: highlight + filter modes
  // were dropped in favour of xterm.js native search-addon. Search is now
  // surfaced via the LogsTerminal-internal find bar (openSearch / findNext /
  // findPrevious / clearSearch) and exercised separately below.

  test('wrapLines prop change calls setWordWrap', async () => {
    const wrapper = mount(LogsTerminal, { props: defaultProps({ wrapLines: false }) })
    await flushPromises()
    mockStore.setWordWrap.mockClear()

    await wrapper.setProps({ wrapLines: true })
    expect(mockStore.setWordWrap).toHaveBeenCalledWith('tab-1', true)

    await wrapper.setProps({ wrapLines: false })
    expect(mockStore.setWordWrap).toHaveBeenCalledWith('tab-1', false)

    wrapper.unmount()
  })

  // autoScroll prop removed -- xterm.js handles "stick to bottom unless the
  // user scrolled up" natively, so the toggle and its scrollToBottom hook
  // were redundant.

  test('replayKey bump forces clear + full replay (un-filter regression)', async () => {
    // Repro of the bug fixed in <pending commit>: turning off a filter swaps
    // logs.value from filteredBuffer (small) to rawBuffer (full). The previous
    // lastWritten cursor is still findable INSIDE rawBuffer (mid-array), so
    // the naive delta watcher computes `slice(cursor+1)` and never writes the
    // raw entries that came BEFORE the cursor -- which were never sent to
    // xterm during the filtered phase. useResourceLogs.replayKey bumps on
    // every structural rebuild; here we simulate that with a prop change.
    const m1 = makeEntry('match-1')
    const m2 = makeEntry('match-2')
    const r1 = makeEntry('raw-1')
    const r2 = makeEntry('raw-2')

    // Phase A: filter is "on" -- only matched entries reach the terminal.
    const wrapper = mount(LogsTerminal, {
      props: defaultProps({ logs: [m1, m2], replayKey: 1 }),
    })
    await flushPromises()
    expect(mockStore.write).toHaveBeenCalledWith('tab-1', 'match-1\r\nmatch-2\r\n')
    mockStore.write.mockClear()
    mockStore.clear.mockClear()

    // Phase B: user un-filters -- replayKey bumps; logs.value now contains
    // [raw-1, match-1, raw-2, match-2] (mix of unmatched + matched). The
    // delta watcher MUST clear + replay everything, NOT just the tail
    // anchored at match-2.
    await wrapper.setProps({
      logs: [r1, m1, r2, m2],
      replayKey: 2,
    })
    await flushPromises()

    expect(mockStore.clear).toHaveBeenCalledWith('tab-1')
    expect(mockStore.write).toHaveBeenCalledTimes(1)
    expect(mockStore.write).toHaveBeenCalledWith(
      'tab-1',
      'raw-1\r\nmatch-1\r\nraw-2\r\nmatch-2\r\n',
    )

    wrapper.unmount()
  })

  test('replayKey unchanged across appends keeps delta-only path', async () => {
    // Regression guard for the optimisation: when only the buffer grew and
    // no structural rebuild happened, replayKey is stable so the watcher
    // must NOT clear -- it must keep the delta-only write path that backs
    // the live tailing perf characteristics.
    const a = makeEntry('a')
    const b = makeEntry('b')
    const wrapper = mount(LogsTerminal, {
      props: defaultProps({ logs: [a], replayKey: 5 }),
    })
    await flushPromises()
    mockStore.write.mockClear()
    mockStore.clear.mockClear()

    await wrapper.setProps({ logs: [a, b], replayKey: 5 })
    await flushPromises()

    expect(mockStore.clear).not.toHaveBeenCalled()
    expect(mockStore.write).toHaveBeenCalledTimes(1)
    expect(mockStore.write).toHaveBeenCalledWith('tab-1', 'b\r\n')

    wrapper.unmount()
  })

  test('exposed clear() drops buffer + resets delta index', async () => {
    const logs = [makeEntry('x'), makeEntry('y')]
    const wrapper = mount(LogsTerminal, { props: defaultProps({ logs }) })
    await flushPromises()
    mockStore.clear.mockClear()
    mockStore.write.mockClear()

    // Trigger the exposed method.
    const exposed = wrapper.vm as unknown as { clear: () => void }
    exposed.clear()
    expect(mockStore.clear).toHaveBeenCalledWith('tab-1')

    // After exposed clear() resets lastWrittenIndex to 0, the next prop
    // update should write the FULL buffer (because newLen >= 0 but
    // lastWrittenIndex is 0 → slice(0) returns all entries) -- batched into
    // ONE write call.
    await wrapper.setProps({ logs: [...logs, makeEntry('z')] })
    await flushPromises()

    expect(mockStore.write).toHaveBeenCalledTimes(1)
    expect(mockStore.write).toHaveBeenCalledWith('tab-1', 'x\r\ny\r\nz\r\n')

    wrapper.unmount()
  })

  test('exposed copyAll() returns serialized terminal output', async () => {
    const wrapper = mount(LogsTerminal, { props: defaultProps() })
    await flushPromises()

    const exposed = wrapper.vm as unknown as { copyAll: () => string }
    expect(exposed.copyAll()).toBe('serialized')
    expect(mockStore.serialize).toHaveBeenCalledWith('tab-1')

    wrapper.unmount()
  })

  test('exposed scrollToBottom() calls store', async () => {
    const wrapper = mount(LogsTerminal, { props: defaultProps({ autoScroll: false }) })
    await flushPromises()
    mockStore.scrollToBottom.mockClear()

    const exposed = wrapper.vm as unknown as { scrollToBottom: () => void }
    exposed.scrollToBottom()
    expect(mockStore.scrollToBottom).toHaveBeenCalledWith('tab-1')

    wrapper.unmount()
  })

  test('the context menu copies the terminal selection', async () => {
    // The menu used to read window.getSelection(), empty over xterm's canvas,
    // and its outside-click listener closed it before its own button ran.
    const wrapper = mount(LogsTerminal, { props: defaultProps(), attachTo: document.body })
    await flushPromises()

    await wrapper.find('.logs-terminal').trigger('contextmenu')
    await new Promise((resolve) => requestAnimationFrame(resolve))
    await flushPromises()
    const button = wrapper.find('button')
    expect(button.text()).toBe('Copy')

    button.element.click()
    await flushPromises()
    expect(mockStore.copySelection).toHaveBeenCalledWith('selected line')
    expect(wrapper.text()).not.toContain('Copy')

    wrapper.unmount()
  })

  test('a click outside the context menu closes it without copying', async () => {
    const wrapper = mount(LogsTerminal, { props: defaultProps(), attachTo: document.body })
    await flushPromises()

    await wrapper.find('.logs-terminal').trigger('contextmenu')
    await new Promise((resolve) => requestAnimationFrame(resolve))
    await flushPromises()
    document.body.click()
    await flushPromises()
    expect(wrapper.text()).not.toContain('Copy')
    expect(mockStore.copySelection).not.toHaveBeenCalled()

    wrapper.unmount()
  })

  // Highlight tests removed: setHighlight is gone. The xterm-native search
  // surface (findNext / findPrevious / clearSearch) replaces it and is
  // covered by xtermLogsStore.test.ts directly.
})
