/**
 * StatusKpiGrid.test.ts - Unit tests for StatusKpiGrid component
 *
 * Tests both grid mode (items > 2) and compact mode (items <= 2).
 * Mounted with @vue/test-utils and a test router (its reference links call
 * useRouter()).
 */

import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import { useTestRouter } from '@/test/router'
import StatusKpiGrid from '../StatusKpiGrid.vue'
import type { KpiItem } from '../statusKpiUtils'

useTestRouter()

/** Helper: pad items to ≥3 to force grid mode */
function gridItems(...items: KpiItem[]): KpiItem[] {
  const padded = [...items]
  while (padded.length < 3) padded.push({ label: `_pad${padded.length}`, value: '—' })
  return padded
}

describe('StatusKpiGrid', () => {
  // ─── Title ─────────────────────────────────────────────────────

  test('renders title in legend', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Deployment', items: [] },
    })
    const legend = wrapper.find('legend')
    expect(legend.text()).toBe('Deployment')
    expect(legend.classes()).toContain('section-title')
  })

  test('renders wrapped fieldset with section-card class', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: [] },
    })
    expect(wrapper.find('fieldset').classes()).toContain('section-card')
  })

  // ─── Grid mode (items > 2) ────────────────────────────────────

  test('renders kpi-grid div when items > 2', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'A', value: '1' }) },
    })
    expect(wrapper.find('.kpi-grid').exists()).toBe(true)
    expect(wrapper.find('.kpi-compact').exists()).toBe(false)
  })

  test('renders scalar value with valueClass in grid mode', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'Ready', value: '3/3', valueClass: 'text-status-success' }) },
    })
    const valueSpan = wrapper.find('.kpi-value')
    expect(valueSpan.text()).toBe('3/3')
    expect(valueSpan.classes()).toContain('text-status-success')
  })

  test('renders sub-line when provided', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'Strategy', value: 'RollingUpdate', small: true, sub: '1 / 0' }) },
    })
    expect(wrapper.find('.kpi-sub').text()).toBe('1 / 0')
  })

  test('renders chips instead of value when chips provided', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'Selector', chips: ['app=nginx', 'tier=frontend'] }) },
    })
    const chipElements = wrapper.findAll('.chip--label')
    expect(chipElements).toHaveLength(2)
    expect(chipElements[0].text()).toBe('app=nginx')
  })

  test('applies kpi-card--alert class when alert=true', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'Unavailable', value: '1', alert: true }) },
    })
    const alertCard = wrapper.findAll('.kpi-card').find(c => c.text().includes('Unavailable'))
    expect(alertCard?.classes()).toContain('kpi-card--alert')
  })

  test('does not apply kpi-card--alert when alert=false', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'Ready', value: '3/3' }) },
    })
    const card = wrapper.findAll('.kpi-card').find(c => c.text().includes('Ready'))
    expect(card?.classes()).not.toContain('kpi-card--alert')
  })

  // kpi-value--small class removed — all values use uniform 0.875rem size

  test('renders multiple cards correctly', () => {
    const items: KpiItem[] = [
      { label: 'Ready', value: '3/3', valueClass: 'text-status-success' },
      { label: 'Available', value: '3' },
      { label: 'Updated', value: '3' },
      { label: 'Unavailable', value: '0' },
    ]
    const wrapper = mount(StatusKpiGrid, { props: { title: 'Deployment', items } })
    expect(wrapper.findAll('.kpi-card')).toHaveLength(4)
  })

  test('renders no cards for empty items array', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: [] },
    })
    expect(wrapper.findAll('.kpi-card')).toHaveLength(0)
  })

  test('omits value span for chip-only cards', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'Selector', chips: ['app=nginx'] }) },
    })
    const selectorCard = wrapper.findAll('.kpi-card').find(c => c.text().includes('Selector'))
    expect(selectorCard?.find('.kpi-value').exists()).toBe(false)
  })

  test('renders value span when value is empty string', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'Test', value: '' }) },
    })
    const card = wrapper.findAll('.kpi-card').find(c => c.find('.kpi-label').text() === 'Test')
    expect(card?.find('.kpi-value').exists()).toBe(true)
  })

  test('preserves valueClass combinations', () => {
    const wrapper = mount(StatusKpiGrid, {
      props: { title: 'Test', items: gridItems({ label: 'X', value: 'v', valueClass: 'text-status-error' }) },
    })
    const valueSpan = wrapper.findAll('.kpi-value').find(v => v.text() === 'v')
    expect(valueSpan?.classes()).toContain('text-status-error')
  })

  // ─── Compact mode (items <= 2) ────────────────────────────────

  test('renders compact layout when items <= 2', () => {
    const items: KpiItem[] = [
      { label: 'Controller', value: 'k8s.io/ingress-nginx' },
    ]
    const wrapper = mount(StatusKpiGrid, { props: { title: 'Ingress Class', items } })
    expect(wrapper.find('.kpi-compact').exists()).toBe(true)
    expect(wrapper.find('.kpi-grid').exists()).toBe(false)
  })

  test('renders compact label and value inline', () => {
    const items: KpiItem[] = [
      { label: 'Controller', value: 'k8s.io/ingress-nginx' },
      { label: 'Scope', value: 'Cluster' },
    ]
    const wrapper = mount(StatusKpiGrid, { props: { title: 'Test', items } })
    const rows = wrapper.findAll('.kpi-compact-row')
    expect(rows).toHaveLength(2)
    expect(rows[0].find('.kpi-compact-label').text()).toBe('Controller')
    expect(rows[0].find('.kpi-compact-value').text()).toBe('k8s.io/ingress-nginx')
  })

  test('renders chips in compact mode', () => {
    const items: KpiItem[] = [
      { label: 'Secrets', chips: ['default-token', 'tls-cert'] },
    ]
    const wrapper = mount(StatusKpiGrid, { props: { title: 'Test', items } })
    expect(wrapper.find('.kpi-compact').exists()).toBe(true)
    expect(wrapper.findAll('.chip--label')).toHaveLength(2)
  })

  test('applies valueClass in compact mode', () => {
    const items: KpiItem[] = [
      { label: 'Status', value: 'Active', valueClass: 'text-status-success' },
    ]
    const wrapper = mount(StatusKpiGrid, { props: { title: 'Test', items } })
    const value = wrapper.find('.kpi-compact-value')
    expect(value.classes()).toContain('text-status-success')
  })

  test('switches from compact to grid when items grow beyond 2', () => {
    const items2: KpiItem[] = [
      { label: 'A', value: '1' },
      { label: 'B', value: '2' },
    ]
    const items3: KpiItem[] = [
      { label: 'A', value: '1' },
      { label: 'B', value: '2' },
      { label: 'C', value: '3' },
    ]
    const w2 = mount(StatusKpiGrid, { props: { title: 'Test', items: items2 } })
    const w3 = mount(StatusKpiGrid, { props: { title: 'Test', items: items3 } })
    expect(w2.find('.kpi-compact').exists()).toBe(true)
    expect(w3.find('.kpi-grid').exists()).toBe(true)
  })
})
