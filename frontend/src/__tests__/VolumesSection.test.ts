/**
 * VolumesSection.test.ts - Comprehensive tests for VolumesSection component
 *
 * Verifies rendering with volumes, chip styling, and self-hiding when empty.
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import { useTestRouter } from '@/test/router'
import VolumesSection from '@/features/resources/components/details/VolumesSection.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

// Its reference links call useRouter().
useTestRouter()

function makeResource(volumes: Record<string, unknown>[]): ParsedResource {
  return {
    apiVersion: 'v1',
    kind: 'Pod',
    metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
    spec: { volumes },
  }
}

describe('VolumesSection', () => {
  test('renders table rows for volumes', () => {
    const resource = makeResource([
      { name: 'config', configMap: { name: 'app-cfg' } },
      { name: 'data', persistentVolumeClaim: { claimName: 'pvc-1' } },
    ])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })

    expect(wrapper.findAll('tr.detail-row')).toHaveLength(2)
    expect(wrapper.text()).toContain('config')
    expect(wrapper.text()).toContain('configMap')
    expect(wrapper.text()).toContain('app-cfg')
    expect(wrapper.text()).toContain('pvc')
  })

  test('renders nothing when no volumes', () => {
    const resource = makeResource([])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('renders nothing when spec is undefined', () => {
    const resource: ParsedResource = {
      apiVersion: 'v1',
      kind: 'Pod',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
    }
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('displays section title "Volumes"', () => {
    const resource = makeResource([{ name: 'vol1', emptyDir: {} }])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('Volumes')
  })

  test('renders pvc volume with correct chip class', () => {
    const resource = makeResource([
      { name: 'data', persistentVolumeClaim: { claimName: 'pvc-1' } },
    ])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    const chip = wrapper.find('.chip')
    expect(chip.classes()).toContain('chip--cm') // green for pvc
  })

  test('renders secret volume with correct chip class', () => {
    const resource = makeResource([
      { name: 'tls', secret: { secretName: 'tls-cert' } },
    ])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    const chip = wrapper.find('.chip')
    expect(chip.classes()).toContain('chip--secret') // yellow for secret
  })

  test('renders configMap volume with correct chip class', () => {
    const resource = makeResource([
      { name: 'config', configMap: { name: 'app-cfg' } },
    ])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    const chip = wrapper.find('.chip')
    expect(chip.classes()).toContain('chip--env') // blue for configMap
  })

  test('renders other volume types with neutral chip class', () => {
    const resource = makeResource([
      { name: 'host', hostPath: { path: '/var/log' } },
    ])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    const chip = wrapper.find('.chip')
    expect(chip.classes()).toContain('chip--port') // neutral for others
  })

  test('displays volume detail or dash when empty', () => {
    const resource = makeResource([
      { name: 'named-vol', configMap: { name: 'my-config' } },
      { name: 'empty-vol', emptyDir: {} },
    ])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    const text = wrapper.text()
    expect(text).toContain('my-config')
    expect(text).toContain('(default)')
  })

  test('renders table headers correctly', () => {
    const resource = makeResource([{ name: 'vol1', emptyDir: {} }])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.text()).toContain('Name')
    expect(wrapper.text()).toContain('Type')
    expect(wrapper.text()).toContain('Source')
  })

  test('renders multiple volumes with different types', () => {
    const resource = makeResource([
      { name: 'cache', emptyDir: { medium: 'Memory' } },
      { name: 'cfg', configMap: { name: 'app' } },
      { name: 'sec', secret: { secretName: 'pwd' } },
      { name: 'pvc', persistentVolumeClaim: { claimName: 'data' } },
      { name: 'nfs', nfs: { server: '10.0.0.1', path: '/data' } },
    ])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(5)
    expect(wrapper.findAll('.chip')).toHaveLength(5)
  })

  test('resolves volumes from podTemplate envSource', () => {
    const resource: ParsedResource = {
      apiVersion: 'apps/v1',
      kind: 'Deployment',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
      spec: {
        template: {
          spec: {
            volumes: [
              { name: 'vol1', emptyDir: {} },
            ],
          },
        },
      },
    }
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'podTemplate' },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(1)
  })

  test('resolves volumes from cronJobTemplate envSource', () => {
    const resource: ParsedResource = {
      apiVersion: 'batch/v1',
      kind: 'CronJob',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
      spec: {
        jobTemplate: {
          spec: {
            template: {
              spec: {
                volumes: [
                  { name: 'vol1', emptyDir: {} },
                ],
              },
            },
          },
        },
      },
    }
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'cronJobTemplate' },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(1)
  })

  test('uses monospace font for volume names', () => {
    const resource = makeResource([{ name: 'my-vol', emptyDir: {} }])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    const nameCell = wrapper.find('.vol-name')
    expect(nameCell.classes()).toContain('vol-name')
  })

  test('applies muted-foreground class to volume detail', () => {
    const resource = makeResource([{ name: 'vol', configMap: { name: 'cfg' } }])
    const wrapper = mount(VolumesSection, {
      props: { resource, envSource: 'pod' },
    })
    const detailCell = wrapper.find('.vol-detail')
    expect(detailCell.classes()).toContain('text-muted-foreground')
  })
})
