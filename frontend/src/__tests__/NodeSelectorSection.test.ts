/**
 * NodeSelectorSection.test.ts - Tests for NodeSelectorSection component
 *
 * Verifies chip rendering for nodeSelector entries and parsed nodeAffinity rules.
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import NodeSelectorSection from '@/features/resources/components/details/NodeSelectorSection.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

function makeResource(spec: Record<string, unknown>): ParsedResource {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
    spec,
  }
}

describe('NodeSelectorSection', () => {
  // ─── nodeSelector chips ───────────────────────────────────────────

  test('renders chips for each selector entry', () => {
    const resource = makeResource({
      nodeSelector: { 'kubernetes.io/os': 'linux', 'disk': 'ssd' },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })

    const chips = wrapper.findAll('.chip--env')
    expect(chips).toHaveLength(2)
    expect(wrapper.text()).toContain('kubernetes.io/os=linux')
    expect(wrapper.text()).toContain('disk=ssd')
  })

  test('renders nothing when no nodeSelector and no nodeAffinity', () => {
    const resource = makeResource({})
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('displays section title "Node Selector"', () => {
    const resource = makeResource({
      nodeSelector: { 'disk': 'ssd' },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('Node Selector')
    expect(wrapper.text()).toContain('Selector:')
  })

  test('renders single nodeSelector entry', () => {
    const resource = makeResource({
      nodeSelector: { 'kubernetes.io/os': 'linux' },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.findAll('.chip--env')).toHaveLength(1)
  })

  test('renders multiple nodeSelector entries', () => {
    const resource = makeResource({
      nodeSelector: { a: '1', b: '2', c: '3' },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.findAll('.chip--env')).toHaveLength(3)
  })

  test('formats nodeSelector entry as key=value', () => {
    const resource = makeResource({
      nodeSelector: { 'myLabel': 'myValue' },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('myLabel=myValue')
  })

  test('handles empty nodeSelector object', () => {
    const resource = makeResource({ nodeSelector: {} })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('handles null nodeSelector', () => {
    const resource = makeResource({ nodeSelector: null })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  // ─── nodeAffinity rules ───────────────────────────────────────────

  test('shows required nodeAffinity rules as yellow chips', () => {
    const resource = makeResource({
      affinity: {
        nodeAffinity: {
          requiredDuringSchedulingIgnoredDuringExecution: {
            nodeSelectorTerms: [{
              matchExpressions: [{
                key: 'kubernetes.io/arch',
                operator: 'In',
                values: ['amd64'],
              }],
            }],
          },
        },
      },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(true)
    expect(wrapper.text()).toContain('Required:')
    expect(wrapper.text()).toContain('kubernetes.io/arch')
    expect(wrapper.text()).toContain('In')
    expect(wrapper.text()).toContain('[amd64]')
    expect(wrapper.find('.chip--secret').exists()).toBe(true)
  })

  test('shows preferred nodeAffinity rules with weight', () => {
    const resource = makeResource({
      affinity: {
        nodeAffinity: {
          preferredDuringSchedulingIgnoredDuringExecution: [{
            weight: 10,
            preference: {
              matchExpressions: [{
                key: 'zone',
                operator: 'In',
                values: ['us-east-1a', 'us-east-1b'],
              }],
            },
          }],
        },
      },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('Preferred:')
    expect(wrapper.text()).toContain('zone')
    expect(wrapper.text()).toContain('In')
    expect(wrapper.text()).toContain('[us-east-1a, us-east-1b]')
    expect(wrapper.text()).toContain('(w:10)')
    expect(wrapper.find('.chip--port').exists()).toBe(true)
  })

  test('shows both required and preferred rules', () => {
    const resource = makeResource({
      affinity: {
        nodeAffinity: {
          requiredDuringSchedulingIgnoredDuringExecution: {
            nodeSelectorTerms: [{
              matchExpressions: [{ key: 'arch', operator: 'In', values: ['amd64'] }],
            }],
          },
          preferredDuringSchedulingIgnoredDuringExecution: [{
            weight: 5,
            preference: {
              matchExpressions: [{ key: 'zone', operator: 'In', values: ['eu-west-1'] }],
            },
          }],
        },
      },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('Required:')
    expect(wrapper.text()).toContain('Preferred:')
  })

  test('hides when nodeAffinity exists but has no rules', () => {
    const resource = makeResource({
      affinity: { nodeAffinity: {} },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('hides when nodeAffinity preferred is empty array', () => {
    const resource = makeResource({
      affinity: { nodeAffinity: { preferredDuringSchedulingIgnoredDuringExecution: [] } },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('Exists operator shows no values', () => {
    const resource = makeResource({
      affinity: {
        nodeAffinity: {
          requiredDuringSchedulingIgnoredDuringExecution: {
            nodeSelectorTerms: [{
              matchExpressions: [{ key: 'gpu', operator: 'Exists', values: [] }],
            }],
          },
        },
      },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('gpu')
    expect(wrapper.text()).toContain('Exists')
    expect(wrapper.text()).not.toContain('[]')
  })

  // ─── both nodeSelector + nodeAffinity ─────────────────────────────

  test('displays both nodeSelector chips and affinity rules', () => {
    const resource = makeResource({
      nodeSelector: { 'disk': 'ssd' },
      affinity: {
        nodeAffinity: {
          requiredDuringSchedulingIgnoredDuringExecution: {
            nodeSelectorTerms: [{
              matchExpressions: [{ key: 'arch', operator: 'In', values: ['amd64'] }],
            }],
          },
        },
      },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('disk=ssd')
    expect(wrapper.text()).toContain('Required:')
    expect(wrapper.text()).toContain('arch')
  })

  test('handles affinity without nodeAffinity (only podAffinity)', () => {
    const resource = makeResource({
      affinity: { podAffinity: {} },
    })
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  // ─── envSource resolution ─────────────────────────────────────────

  test('resolves nodeSelector from podTemplate envSource', () => {
    const resource: ParsedResource = {
      apiVersion: 'apps/v1',
      kind: 'Deployment',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
      spec: {
        template: {
          spec: {
            nodeSelector: { 'gpu': 'true' },
          },
        },
      },
    }
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'podTemplate' },
    })
    expect(wrapper.findAll('.chip--env')).toHaveLength(1)
    expect(wrapper.text()).toContain('gpu=true')
  })

  test('resolves nodeSelector from cronJobTemplate envSource', () => {
    const resource: ParsedResource = {
      apiVersion: 'batch/v1',
      kind: 'CronJob',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
      spec: {
        jobTemplate: {
          spec: {
            template: {
              spec: {
                nodeSelector: { 'rack': '4b' },
              },
            },
          },
        },
      },
    }
    const wrapper = mount(NodeSelectorSection, {
      props: { resource, envSource: 'cronJobTemplate' },
    })
    expect(wrapper.findAll('.chip--env')).toHaveLength(1)
    expect(wrapper.text()).toContain('rack=4b')
  })
})
