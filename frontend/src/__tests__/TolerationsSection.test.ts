/**
 * TolerationsSection.test.ts - Comprehensive tests for TolerationsSection component
 *
 * Verifies rendering with tolerations, effect chips, and self-hiding when empty.
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import TolerationsSection from '@/features/resources/components/details/TolerationsSection.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

function makeResource(tolerations: Record<string, unknown>[]): ParsedResource {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
    spec: { tolerations },
  }
}

describe('TolerationsSection', () => {
  test('renders toleration rows', () => {
    const resource = makeResource([
      { key: 'node.kubernetes.io/not-ready', operator: 'Exists', effect: 'NoExecute', tolerationSeconds: 300 },
      { key: 'dedicated', operator: 'Equal', value: 'gpu', effect: 'NoSchedule' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })

    expect(wrapper.findAll('tr.detail-row')).toHaveLength(2)
    expect(wrapper.text()).toContain('node.kubernetes.io/not-ready')
    expect(wrapper.text()).toContain('300s')
    expect(wrapper.text()).toContain('NoSchedule')
  })

  test('displays * for keyless toleration', () => {
    const resource = makeResource([{ operator: 'Exists' }])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('*')
  })

  test('renders nothing when no tolerations', () => {
    const resource = makeResource([])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('displays section title "Tolerations"', () => {
    const resource = makeResource([{ key: 'test', operator: 'Equal' }])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('Tolerations')
  })

  test('renders NoSchedule effect with correct chip class', () => {
    const resource = makeResource([
      { key: 'test', effect: 'NoSchedule' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    const chip = wrapper.find('.chip')
    expect(chip.text()).toBe('NoSchedule')
    expect(chip.classes()).toContain('chip--secret') // yellow for NoSchedule
  })

  test('renders NoExecute effect with correct chip class', () => {
    const resource = makeResource([
      { key: 'test', effect: 'NoExecute' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    const chip = wrapper.find('.chip')
    expect(chip.text()).toBe('NoExecute')
    expect(chip.classes()).toContain('chip--env') // blue for NoExecute
  })

  test('renders PreferNoSchedule effect with correct chip class', () => {
    const resource = makeResource([
      { key: 'test', effect: 'PreferNoSchedule' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    const chip = wrapper.find('.chip')
    expect(chip.text()).toBe('PreferNoSchedule')
    expect(chip.classes()).toContain('chip--port') // neutral for PreferNoSchedule
  })

  test('renders "Any" when no effect specified', () => {
    const resource = makeResource([
      { key: 'test', operator: 'Equal', value: 'v' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('Any')
  })

  test('formats tolerationSeconds with "s" suffix', () => {
    const resource = makeResource([
      { key: 'test', tolerationSeconds: 600 },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('600s')
  })

  test('displays dash when tolerationSeconds is undefined', () => {
    const resource = makeResource([
      { key: 'test' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    const text = wrapper.text()
    expect(text).toContain('—')
  })

  test('handles zero tolerationSeconds', () => {
    const resource = makeResource([
      { key: 'test', tolerationSeconds: 0 },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('0s')
  })

  test('displays dash when toleration value is undefined', () => {
    const resource = makeResource([
      { key: 'test', operator: 'Exists' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    const text = wrapper.text()
    const cells = wrapper.findAll('td')
    // Value cell should contain '—'
    expect(cells.some(cell => cell.text().includes('—'))).toBe(true)
  })

  test('renders table headers correctly', () => {
    const resource = makeResource([{ key: 'test', operator: 'Equal' }])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('Key')
    expect(wrapper.text()).toContain('Operator')
    expect(wrapper.text()).toContain('Value')
    expect(wrapper.text()).toContain('Effect')
    expect(wrapper.text()).toContain('Seconds')
  })

  test('renders multiple tolerations', () => {
    const resource = makeResource([
      { key: 'gpu', operator: 'Equal', value: 'true', effect: 'NoSchedule' },
      { key: 'memory', operator: 'Equal', value: 'high', effect: 'NoExecute', tolerationSeconds: 300 },
      { operator: 'Exists', effect: 'NoExecute', tolerationSeconds: 600 },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(3)
  })

  test('uses monospace font for key and value', () => {
    const resource = makeResource([
      { key: 'my-key', operator: 'Equal', value: 'my-value' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    const monoFields = wrapper.findAll('.tol-mono')
    expect(monoFields.length).toBeGreaterThan(0)
  })

  test('applies muted-foreground to operator and seconds cells', () => {
    const resource = makeResource([
      { key: 'test', operator: 'Equal', value: 'v', tolerationSeconds: 300 },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    const mutedCells = wrapper.findAll('.text-muted-foreground')
    expect(mutedCells.length).toBeGreaterThan(0)
  })

  test('resolves tolerations from podTemplate envSource', () => {
    const resource: ParsedResource = {
      apiVersion: 'apps/v1',
      kind: 'Deployment',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
      spec: {
        template: {
          spec: {
            tolerations: [
              { key: 'test', operator: 'Equal', value: 'v' },
            ],
          },
        },
      },
    }
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'podTemplate' },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(1)
  })

  test('resolves tolerations from cronJobTemplate envSource', () => {
    const resource: ParsedResource = {
      apiVersion: 'batch/v1',
      kind: 'CronJob',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
      spec: {
        jobTemplate: {
          spec: {
            template: {
              spec: {
                tolerations: [
                  { key: 'test', operator: 'Equal', value: 'v' },
                ],
              },
            },
          },
        },
      },
    }
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'cronJobTemplate' },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(1)
  })

  test('displays complex toleration with all fields', () => {
    const resource = makeResource([
      {
        key: 'node.kubernetes.io/not-ready',
        operator: 'Exists',
        effect: 'NoExecute',
        tolerationSeconds: 300,
      },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    const text = wrapper.text()
    expect(text).toContain('node.kubernetes.io/not-ready')
    expect(text).toContain('Exists')
    expect(text).toContain('NoExecute')
    expect(text).toContain('300s')
  })

  test('handles toleration with only key and operator', () => {
    const resource = makeResource([
      { key: 'dedicated', operator: 'Exists' },
    ])
    const wrapper = mount(TolerationsSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(1)
    const text = wrapper.text()
    expect(text).toContain('dedicated')
    expect(text).toContain('Exists')
  })
})
