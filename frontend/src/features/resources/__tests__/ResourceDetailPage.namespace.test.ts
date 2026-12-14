/**
 * ResourceDetailPage.namespace.test.ts — a Secret or ConfigMap
 * opened without ?ns= says the namespace is missing and opens nothing: no
 * live stream, no hotkeys, no action toolbar, Pin, Topology or Refresh. With the
 * namespace, and for any other kind without it, the page works as before.
 */
import { describe, it, expect, beforeEach, vi } from 'vitest'
import { computed, ref, toValue } from 'vue'
import { mount } from '@vue/test-utils'

const route = { params: {} as Record<string, string>, query: {} as Record<string, string>, meta: {} }
vi.mock('vue-router', () => ({
  useRoute: () => route,
  useRouter: () => ({ back: vi.fn(), push: vi.fn() }),
}))

let liveEnabled: (() => boolean) | undefined
vi.mock('@/composables/useResourceDetailLive', () => ({
  useResourceDetailLive: (options: { enabled?: () => boolean }) => {
    liveEnabled = options.enabled
    return { resource: ref(null), containerMetrics: ref(new Map()), status: ref('loading'), error: ref(null), reconnect: vi.fn() }
  },
}))

let keyboardEnabled: unknown
vi.mock('../composables/useDetailActionKeyboard', () => ({
  useDetailActionKeyboard: (_options: unknown, enabled: unknown) => { keyboardEnabled = enabled },
}))
vi.mock('../composables/useDetailActions', () => ({
  useDetailActions: () => ({
    actions: computed(() => []), executeAction: vi.fn(), hasActions: computed(() => true),
  }),
}))
vi.mock('@/composables/useDetailSubscriptions', () => ({ useDetailSubscriptions: () => ({ events: ref([]) }) }))
vi.mock('@/composables/usePinAction', () => ({
  usePinAction: () => ({
    isPinnable: computed(() => true), isCurrentViewPinned: computed(() => false),
    isPinDisabled: computed(() => false), pinTooltip: computed(() => 'Pin'), togglePin: vi.fn(),
  }),
}))
vi.mock('@/stores/notificationStore', () => ({ useNotificationStore: () => ({}) }))
vi.mock('@/features/reports/utils/kindMapping', () => ({ isTopologyAvailable: () => true }))

import ResourceDetailPage from '../ResourceDetailPage.vue'

function open(resourceType: string, ns?: string) {
  route.params = { cluster: 'c1', resourceType, name: 'thing' }
  route.query = ns ? { ns } : {}
  return mount(ResourceDetailPage, { global: { stubs: { GenericDetail: true } } })
}

describe('ResourceDetailPage without a namespace', () => {
  beforeEach(() => {
    liveEnabled = undefined
    keyboardEnabled = undefined
  })

  for (const kind of ['secrets', 'configmaps']) {
    it(`${kind}: says the namespace is missing and opens nothing`, () => {
      const page = open(kind)
      expect(page.find('[data-testid="detail-namespace-missing"]').exists()).toBe(true)
      expect(liveEnabled?.()).toBe(false)
      expect(toValue(keyboardEnabled as () => boolean)).toBe(false)
      expect(page.find('[data-testid="detail-actions"]').exists()).toBe(false)
      expect(page.find('[title="Pin"]').exists()).toBe(false)
      expect(page.find('[title="Topology"]').exists()).toBe(false)
      expect(page.find('[title="Refresh"]').exists()).toBe(false)
    })

    it(`${kind} with its namespace: as before`, () => {
      const page = open(kind, 'default')
      expect(page.find('[data-testid="detail-namespace-missing"]').exists()).toBe(false)
      expect(liveEnabled?.()).toBe(true)
      expect(toValue(keyboardEnabled as () => boolean)).toBe(true)
      expect(page.find('[data-testid="detail-actions"]').exists()).toBe(true)
      expect(page.find('[title="Pin"]').exists()).toBe(true)
    })
  }

  for (const kind of ['pods', 'nodes']) {
    it(`${kind} without a namespace: as before`, () => {
      const page = open(kind)
      expect(page.find('[data-testid="detail-namespace-missing"]').exists()).toBe(false)
      expect(liveEnabled?.()).toBe(true)
      expect(page.find('[data-testid="detail-actions"]').exists()).toBe(true)
    })
  }
})
