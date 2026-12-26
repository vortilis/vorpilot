/**
 * LogsPanel.buffer.test.ts — the mounted panel: how many lines it asks for, and
 * what the footer says about them. The terminal is a stub.
 */
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { defineComponent, h } from 'vue'
import type { LogEntry } from '@/services/adapters/types'

const stream = vi.hoisted(() => ({
  requests: [] as Record<string, unknown>[],
  send: (_entry: unknown) => {},
}))

vi.mock('@/services/scoutClient', () => {
  const watch = (request: Record<string, unknown>, send: (entry: unknown) => void) => {
    stream.requests.push(request)
    stream.send = send
    return () => {}
  }
  return { useScoutClient: () => ({ watchPodLogs: watch, watchControllerLogs: watch, getManifest: async () => ({}) }) }
})
vi.mock('vue-router', () => ({ useRouter: () => ({ back: () => {} }) }))
vi.mock('@/composables/keyboard', () => ({
  useKeyboardManager: () => ({ registerLayer: () => {}, unregisterLayer: () => {}, setLayerEnabled: () => {} }),
}))
vi.mock('@/stores/xtermLogsStore', () => ({
  routedLogsTerminalKey: () => 'key',
  useXtermLogsStore: () => ({ destroy: () => {} }),
}))
vi.mock('../LogsTerminal.vue', () => ({
  default: defineComponent({
    name: 'LogsTerminal',
    props: ['tabId', 'logs', 'replayKey', 'showPodName', 'showContainerName', 'wrapLines', 'maxLines'],
    emits: ['view'],
    setup: () => () => h('div'),
  }),
}))

import LogsPanel from '../LogsPanel.vue'
import { useBottomPanelStore } from '@/stores/bottomPanelStore'

const resource = { clusterId: 'c', namespace: 'ns', name: 'p', kind: 'pods' }
let wrapper: VueWrapper

async function open(props: Record<string, unknown> = {}) {
  wrapper = mount(LogsPanel, { props: { resource, compact: false, ...props } })
  await flushPromises()
}

async function receive(count: number) {
  for (let i = 0; i < count; i++) {
    stream.send({ message: `line ${i}`, timestamp: new Date(Date.UTC(2026, 11, 25, 10, 0, i)).toISOString() } as LogEntry)
  }
  vi.advanceTimersByTime(3000)
  await flushPromises()
}

const footer = () => wrapper.find('.logs-footer').text().replace(/\s+/g, ' ')
const buffer = (limit: number) => wrapper.findAll('button').find(b => b.text().startsWith(String(limit)))!

describe('LogsPanel - how many lines', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    stream.requests.length = 0
    vi.useFakeTimers()
  })
  afterEach(() => {
    wrapper.unmount()
    vi.useRealTimers()
  })

  test('a tab opened again asks for the number of lines it was left with', async () => {
    vi.spyOn(useBottomPanelStore(), 'getTabFilters').mockReturnValue({ bufferLimit: 5000 } as never)
    await open({ tabId: 'tab', compact: true })
    expect(stream.requests).toHaveLength(1)
    expect(stream.requests[0]).toMatchObject({ tailLines: 5000 })
  })

  test('Buffer 1000 → 5000 reads the log again', async () => {
    await open()
    await receive(1000)
    expect(footer()).toBe('last 1,000 lines streaming')
    await buffer(5000).trigger('click')
    expect(stream.requests).toHaveLength(2)
    expect(stream.requests[1]).toMatchObject({ tailLines: 5000 })
    await receive(1500)
    expect(footer()).toBe('1,500 lines streaming')
    expect(wrapper.findComponent({ name: 'LogsTerminal' }).props('maxLines')).toBe(5000)
  })

  test('the footer says what the terminal does not show', async () => {
    await open()
    await receive(3)
    wrapper.findComponent({ name: 'LogsTerminal' }).vm.$emit('view', { cut: 2, limit: 1170, held: null })
    await flushPromises()
    expect(footer()).toContain('· 2 lines cut at 1,170 characters, Wrap shows them whole')
  })
})
