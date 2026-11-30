/**
 * VolumeClaimTemplatesSection.test.ts - Comprehensive tests for VolumeClaimTemplatesSection
 *
 * Verifies VCT table rendering, access mode chips, and self-hiding when empty.
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import { useTestRouter } from '@/test/router'
import VolumeClaimTemplatesSection from '@/features/resources/components/details/VolumeClaimTemplatesSection.vue'
import type { ParsedResource } from '@/composables/useResourceDetail'

// Its reference links call useRouter().
useTestRouter()

function makeResource(vcts: Record<string, unknown>[]): ParsedResource {
  return {
    apiVersion: 'apps/v1',
    kind: 'StatefulSet',
    metadata: { name: 'test-sts', uid: '1', creationTimestamp: '', resourceVersion: '1' },
    spec: { volumeClaimTemplates: vcts },
  }
}

describe('VolumeClaimTemplatesSection', () => {
  test('renders VCT rows', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        storageClassName: 'gp3',
        accessModes: ['ReadWriteOnce'],
        resources: { requests: { storage: '10Gi' } },
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })

    expect(wrapper.findAll('tr.detail-row')).toHaveLength(1)
    expect(wrapper.text()).toContain('data')
    expect(wrapper.text()).toContain('gp3')
    expect(wrapper.text()).toContain('ReadWriteOnce')
    expect(wrapper.text()).toContain('10Gi')
  })

  test('renders nothing when no VCTs', () => {
    const resource = makeResource([])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('renders nothing when spec has no volumeClaimTemplates', () => {
    const resource: ParsedResource = {
      apiVersion: 'apps/v1',
      kind: 'StatefulSet',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
      spec: {},
    }
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('displays section title "Volume Claim Templates"', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: { accessModes: ['ReadWriteOnce'] },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.text()).toContain('Volume Claim Templates')
  })

  test('renders table headers correctly', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: { accessModes: ['ReadWriteOnce'] },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.text()).toContain('Name')
    expect(wrapper.text()).toContain('Storage Class')
    expect(wrapper.text()).toContain('Access Modes')
    expect(wrapper.text()).toContain('Storage')
  })

  test('renders VCT with all fields', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        storageClassName: 'fast-ssd',
        accessModes: ['ReadWriteOnce'],
        resources: { requests: { storage: '100Gi' } },
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    const text = wrapper.text()
    expect(text).toContain('data')
    expect(text).toContain('fast-ssd')
    expect(text).toContain('ReadWriteOnce')
    expect(text).toContain('100Gi')
  })

  test('displays dash when storageClass is missing', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        accessModes: ['ReadWriteOnce'],
        resources: { requests: { storage: '10Gi' } },
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.text()).toContain('—')
  })

  test('displays dash when storage is missing', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        storageClassName: 'gp3',
        accessModes: ['ReadWriteOnce'],
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.text()).toContain('—')
  })

  test('renders multiple access modes as chips', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        accessModes: ['ReadWriteOnce', 'ReadOnlyMany'],
        resources: { requests: { storage: '10Gi' } },
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.findAll('.chip--port')).toHaveLength(2)
    expect(wrapper.text()).toContain('ReadWriteOnce')
    expect(wrapper.text()).toContain('ReadOnlyMany')
  })

  test('renders single access mode as chip', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        accessModes: ['ReadWriteMany'],
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.findAll('.chip--port')).toHaveLength(1)
    expect(wrapper.text()).toContain('ReadWriteMany')
  })

  test('renders multiple VCTs', () => {
    const resource = makeResource([
      {
        metadata: { name: 'data' },
        spec: {
          storageClassName: 'gp3',
          accessModes: ['ReadWriteOnce'],
          resources: { requests: { storage: '10Gi' } },
        },
      },
      {
        metadata: { name: 'logs' },
        spec: {
          storageClassName: 'standard',
          accessModes: ['ReadWriteMany'],
          resources: { requests: { storage: '5Gi' } },
        },
      },
    ])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(2)
    expect(wrapper.text()).toContain('data')
    expect(wrapper.text()).toContain('logs')
  })

  test('uses monospace font for VCT name', () => {
    const resource = makeResource([{
      metadata: { name: 'my-data' },
      spec: { accessModes: ['ReadWriteOnce'] },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    const nameCell = wrapper.find('.vct-mono')
    expect(nameCell.text()).toContain('my-data')
  })

  test('applies muted-foreground to storageClass cell', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        storageClassName: 'gp3',
        accessModes: ['ReadWriteOnce'],
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    const storageCells = wrapper.findAll('.text-muted-foreground')
    expect(storageCells.length).toBeGreaterThan(0)
  })

  test('renders access modes in chips-row', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        accessModes: ['ReadWriteOnce', 'ReadOnlyMany'],
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.find('.chips-row').exists()).toBe(true)
  })

  test('handles VCT with no accessModes', () => {
    const resource = makeResource([{
      metadata: { name: 'data' },
      spec: {
        storageClassName: 'gp3',
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(1)
    expect(wrapper.findAll('.chip--port')).toHaveLength(0)
  })

  test('handles VCT with large storage value', () => {
    const resource = makeResource([{
      metadata: { name: 'big-data' },
      spec: {
        accessModes: ['ReadWriteOnce'],
        resources: { requests: { storage: '1000Gi' } },
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.text()).toContain('1000Gi')
  })

  test('renders nothing when spec is undefined', () => {
    const resource: ParsedResource = {
      apiVersion: 'apps/v1',
      kind: 'StatefulSet',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
    }
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })

  test('handles VCT with missing metadata', () => {
    const resource = makeResource([{
      spec: {
        storageClassName: 'gp3',
        accessModes: ['ReadWriteOnce'],
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.findAll('tr.detail-row')).toHaveLength(1)
  })

  test('handles three access modes (complex case)', () => {
    const resource = makeResource([{
      metadata: { name: 'complex' },
      spec: {
        accessModes: ['ReadWriteOnce', 'ReadWriteMany', 'ReadOnlyMany'],
        resources: { requests: { storage: '50Gi' } },
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.findAll('.chip--port')).toHaveLength(3)
  })

  test('handles VCT names with special characters', () => {
    const resource = makeResource([{
      metadata: { name: 'data-pvc-01' },
      spec: {
        accessModes: ['ReadWriteOnce'],
      },
    }])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.text()).toContain('data-pvc-01')
  })

  test('renders storage values with proper units', () => {
    const resource = makeResource([
      {
        metadata: { name: 'small' },
        spec: {
          accessModes: ['ReadWriteOnce'],
          resources: { requests: { storage: '1Mi' } },
        },
      },
      {
        metadata: { name: 'medium' },
        spec: {
          accessModes: ['ReadWriteOnce'],
          resources: { requests: { storage: '100Gi' } },
        },
      },
      {
        metadata: { name: 'large' },
        spec: {
          accessModes: ['ReadWriteOnce'],
          resources: { requests: { storage: '1Ti' } },
        },
      },
    ])
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.text()).toContain('1Mi')
    expect(wrapper.text()).toContain('100Gi')
    expect(wrapper.text()).toContain('1Ti')
  })

  test('does not show fieldset element when volumeClaimTemplates is non-array', () => {
    const resource: ParsedResource = {
      apiVersion: 'apps/v1',
      kind: 'StatefulSet',
      metadata: { name: 'test', uid: '1', creationTimestamp: '', resourceVersion: '1' },
      spec: { volumeClaimTemplates: 'invalid' },
    }
    const wrapper = mount(VolumeClaimTemplatesSection, {
      props: { resource },
    })
    expect(wrapper.find('fieldset').exists()).toBe(false)
  })
})
