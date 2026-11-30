/**
 * FilterBar.test.ts — Rendering tests.
 *
 *
 * Coverage:
 *   - Managed-key hiding: orange chips exclude tracker-managed keys;
 *     user-added filters on other keys render as orange.
 *   - Blue RS chip block: URL-derived names, dedupe + sort, single-
 *     element form, non-Deployment drilldown returns [], warmup (no
 *     fieldSelector) returns [], filter to equals on ownerRefs.name only.
 *   - Blue chips have NO × button.
 *   - Chip × handler uses `dismissDrilldown` (not clearDrilldownNavigation).
 *   - Dividers / Clear-All: orange-only state, managed-only edge, mixed.
 *   - `hasAnyFilter` cosmetic edge: managed-only without drilldown
 *     renders the wrapper but no interactive content (regression pin).
 *
 * Harness: @vue/test-utils mount() + memory router so route.query.fieldSelector
 * drives the blue-chip derivation. Pinia auto-reset (src/test/setup.ts).
 */

import { describe, test, expect, vi, beforeEach, afterEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createRouter, createMemoryHistory, type Router } from 'vue-router'
import FilterBar from '../FilterBar.vue'
import { useFieldFilterStore } from '@/stores/fieldFilterStore'
import { useLabelFilterStore } from '@/stores/labelFilterStore'

const NAME_KEY = 'metadata.ownerReferences[].name'
const KIND_KEY = 'metadata.ownerReferences[].kind'

// =============================================================================
// Harness
// =============================================================================

function makeRouter(): Router {
  return createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:path*', component: { template: '<div />' } }],
  })
}

async function mountBar(
  route: { path: string; query: Record<string, string> },
  setup?: (stores: {
    field: ReturnType<typeof useFieldFilterStore>
    label: ReturnType<typeof useLabelFilterStore>
  }) => void,
) {
  const router = makeRouter()
  await router.push(route)
  await router.isReady()
  const field = useFieldFilterStore()
  const label = useLabelFilterStore()
  setup?.({ field, label })
  const wrapper = mount(FilterBar, { global: { plugins: [router] } })
  await flushPromises() // settle any mount-time watchers
  return { wrapper, router, field, label }
}

// =============================================================================
// Tests
// =============================================================================

describe('FilterBar', () => {
  beforeEach(() => {
    vi.useFakeTimers()
  })
  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  // ---------------------------------------------------------------------------
  // Managed-key hiding
  // ---------------------------------------------------------------------------

  describe('managed-key hiding', () => {
    test('hides tracker-managed orange chips on Deployment drilldown', async () => {
      const { wrapper } = await mountBar(
        {
          path: '/c/c1/pods',
          query: {
            drilldownFrom: 'deployments/web',
            fieldSelector:
              'metadata.ownerReferences[].name in (rs-a,rs-b),metadata.ownerReferences[].kind=ReplicaSet',
          },
        },
        ({ field }) => {
          field.setFromSelector(
            'metadata.ownerReferences[].name in (rs-a,rs-b),metadata.ownerReferences[].kind=ReplicaSet',
          )
          field.setManagedKeys(new Set([NAME_KEY, KIND_KEY]))
        },
      )

      // FilterChip components (orange/green) should NOT render for managed keys.
      const chipTexts = wrapper.findAllComponents({ name: 'FilterChip' }).map(c => c.text())
      // No chip text contains the managed key paths.
      for (const text of chipTexts) {
        expect(text).not.toContain('metadata.ownerReferences[].name')
        expect(text).not.toContain('metadata.ownerReferences[].kind')
      }
    })

    test('user-added filter on another key renders as orange chip', async () => {
      const { wrapper } = await mountBar(
        {
          path: '/c/c1/pods',
          query: {
            drilldownFrom: 'deployments/web',
            fieldSelector:
              'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet,status.phase=Running',
          },
        },
        ({ field }) => {
          field.setFromSelector(
            'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet,status.phase=Running',
          )
          field.setManagedKeys(new Set([NAME_KEY, KIND_KEY]))
        },
      )

      const chips = wrapper.findAllComponents({ name: 'FilterChip' })
      // Exactly one FilterChip: status.phase=Running. Managed keys excluded.
      expect(chips).toHaveLength(1)
      expect(chips[0].text()).toContain('status.phase')
    })

    test('no hiding when managedKeys is empty (back-compat)', async () => {
      const { wrapper } = await mountBar(
        {
          path: '/c/c1/pods',
          query: { fieldSelector: 'status.phase=Running,spec.nodeName=n1' },
        },
        ({ field }) => {
          field.setFromSelector('status.phase=Running,spec.nodeName=n1')
          // NO setManagedKeys call.
        },
      )

      const chips = wrapper.findAllComponents({ name: 'FilterChip' })
      expect(chips).toHaveLength(2)
    })
  })

  // ---------------------------------------------------------------------------
  // Blue RS chip block
  // ---------------------------------------------------------------------------

  describe('blue RS chip block', () => {
    test('renders full RS list sorted and deduped', async () => {
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: {
          drilldownFrom: 'deployments/web',
          fieldSelector: 'metadata.ownerReferences[].name in (rs-b,rs-a,rs-c,rs-a),metadata.ownerReferences[].kind=ReplicaSet',
        },
      })

      const blueChips = wrapper.findAll('.bg-primary\\/15.px-1\\.5')
      expect(blueChips.map(c => c.text())).toEqual(['rs-a', 'rs-b', 'rs-c'])
    })

    test('single-element in (rs-a) renders one blue chip', async () => {
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: {
          drilldownFrom: 'deployments/web',
          fieldSelector: 'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet',
        },
      })

      const blueChips = wrapper.findAll('.bg-primary\\/15.px-1\\.5')
      expect(blueChips).toHaveLength(1)
      expect(blueChips[0].text()).toBe('rs-a')
    })

    test('non-Deployment drilldown → no blue chips (even if fieldSelector has owner refs)', async () => {
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: {
          drilldownFrom: 'statefulsets/redis',
          fieldSelector:
            'metadata.ownerReferences[].name=redis-0,metadata.ownerReferences[].kind=StatefulSet',
        },
      })

      const blueChips = wrapper.findAll('.bg-primary\\/15.px-1\\.5')
      expect(blueChips).toHaveLength(0)
    })

    test('Deployment drilldown without fieldSelector (warmup) → no blue chips', async () => {
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: { drilldownFrom: 'deployments/web' },
      })

      const blueChips = wrapper.findAll('.bg-primary\\/15.px-1\\.5')
      expect(blueChips).toHaveLength(0)
    })

    test('Deployment drilldown with unrelated fieldSelector → no blue chips', async () => {
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: {
          drilldownFrom: 'deployments/web',
          fieldSelector: 'status.phase=Running',
        },
      })

      const blueChips = wrapper.findAll('.bg-primary\\/15.px-1\\.5')
      expect(blueChips).toHaveLength(0)
    })

    test('blue chips have NO × button', async () => {
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: {
          drilldownFrom: 'deployments/web',
          fieldSelector: 'metadata.ownerReferences[].name in (rs-a,rs-b),metadata.ownerReferences[].kind=ReplicaSet',
        },
      })

      const blueChips = wrapper.findAll('.bg-primary\\/15.px-1\\.5')
      expect(blueChips).toHaveLength(2)
      // No <button> or inner × inside any blue chip span.
      for (const chip of blueChips) {
        expect(chip.find('button').exists()).toBe(false)
      }
    })

    test('renders "ReplicaSets:" label before blue chips', async () => {
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: {
          drilldownFrom: 'deployments/web',
          fieldSelector: 'metadata.ownerReferences[].name in (rs-a,rs-b),metadata.ownerReferences[].kind=ReplicaSet',
        },
      })

      expect(wrapper.text()).toContain('ReplicaSets:')
    })

    test('"ReplicaSets:" label NOT rendered when no active RS chips', async () => {
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: { drilldownFrom: 'deployments/web' },
      })

      expect(wrapper.text()).not.toContain('ReplicaSets:')
    })

    test('kind=Deployment sentinel (scale-to-0) → no blue chips, no label', async () => {
      // Tracker writes `name=<dep>, kind=Deployment` when no active RSes
      // exist. FilterBar must NOT render deployment name as a ReplicaSet chip.
      const { wrapper } = await mountBar({
        path: '/c/c1/pods',
        query: {
          drilldownFrom: 'deployments/web',
          fieldSelector: 'metadata.ownerReferences[].name=web,metadata.ownerReferences[].kind=Deployment',
        },
      })

      const blueChips = wrapper.findAll('.bg-primary\\/15.px-1\\.5')
      expect(blueChips).toHaveLength(0)
      expect(wrapper.text()).not.toContain('ReplicaSets:')
    })
  })

  // ---------------------------------------------------------------------------
  // Chip × handler uses dismissDrilldown
  // ---------------------------------------------------------------------------

  describe('drilldown chip × handler', () => {
    test('chip × click removes drilldownFrom but keeps fieldSelector (dismissDrilldown)', async () => {
      const { wrapper, router } = await mountBar({
        path: '/c/c1/pods',
        query: {
          drilldownFrom: 'deployments/web',
          fieldSelector: 'metadata.ownerReferences[].name in (rs-a)',
        },
      })

      const replaceSpy = vi.spyOn(router, 'replace')
      const backSpy = vi.spyOn(router, 'back')

      const dismissBtn = wrapper.find('button[aria-label="Dismiss drilldown chip"]')
      expect(dismissBtn.exists()).toBe(true)
      await dismissBtn.trigger('click')

      expect(backSpy).not.toHaveBeenCalled() // NOT clearDrilldownNavigation
      expect(replaceSpy).toHaveBeenCalled()

      const call = replaceSpy.mock.calls[0][0] as { query: Record<string, string | undefined> }
      expect(call.query.drilldownFrom).toBeUndefined()
      // dismissDrilldown preserves fieldSelector
      expect(call.query.fieldSelector).toBe('metadata.ownerReferences[].name in (rs-a)')
    })
  })

  // ---------------------------------------------------------------------------
  // Dividers + Clear-All gating
  // ---------------------------------------------------------------------------

  describe('dividers and Clear-All gating', () => {
    test('Clear-All rendered when user-visible filters present (managed + user)', async () => {
      const { wrapper } = await mountBar(
        {
          path: '/c/c1/pods',
          query: {
            drilldownFrom: 'deployments/web',
            fieldSelector:
              'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet,status.phase=Running',
          },
        },
        ({ field }) => {
          field.setFromSelector(
            'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet,status.phase=Running',
          )
          field.setManagedKeys(new Set([NAME_KEY, KIND_KEY]))
        },
      )

      const clearAll = wrapper.find('button[aria-label="Clear all filters"]')
      expect(clearAll.exists()).toBe(true)
    })

    test('Clear-All NOT rendered when only managed-key filters exist', async () => {
      const { wrapper } = await mountBar(
        {
          path: '/c/c1/pods',
          query: {
            drilldownFrom: 'deployments/web',
            fieldSelector:
              'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet',
          },
        },
        ({ field }) => {
          field.setFromSelector(
            'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet',
          )
          field.setManagedKeys(new Set([NAME_KEY, KIND_KEY]))
        },
      )

      const clearAll = wrapper.find('button[aria-label="Clear all filters"]')
      expect(clearAll.exists()).toBe(false)
    })

    test('cosmetic edge: managed-only without drilldown renders empty wrapper', async () => {
      // Regression pin for the `hasAnyFilter` term choice (reads
      // fieldStore.hasFilters, not visibleFieldFilters.length > 0). In
      // normal flow a drilldown is always present when managed keys exist,
      // so this path is unreachable — but pinning catches any future
      // non-tracker caller that registers managed keys without a drilldown.
      const { wrapper } = await mountBar(
        {
          path: '/c/c1/pods',
          query: {
            fieldSelector:
              'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet',
          },
        },
        ({ field }) => {
          field.setFromSelector(
            'metadata.ownerReferences[].name in (rs-a),metadata.ownerReferences[].kind=ReplicaSet',
          )
          field.setManagedKeys(new Set([NAME_KEY, KIND_KEY]))
        },
      )

      // Wrapper present because hasAnyFilter reads fieldStore.hasFilters.
      expect(wrapper.find('.flex.items-center.gap-2.px-3').exists()).toBe(true)
      // No drilldown icon (ArrowDownRight).
      expect(wrapper.find('.lucide-arrow-down-right').exists()).toBe(false)
      // No FilterChip (orange chips all filtered out).
      expect(wrapper.findAllComponents({ name: 'FilterChip' })).toHaveLength(0)
      // No blue RS chips (no drilldown → not a Deployment drilldown).
      expect(wrapper.findAll('.bg-primary\\/15.px-1\\.5')).toHaveLength(0)
      // No Clear-All.
      expect(wrapper.find('button[aria-label="Clear all filters"]').exists()).toBe(false)
    })
  })
})
