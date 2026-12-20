/**
 * StorageCreatePages.test.ts — the PersistentVolumeClaim and
 * HorizontalPodAutoscaler create pages mounted in a router, and a
 * StatefulSet's claim templates. PVC: the default class named, with the
 * WaitForFirstConsumer hint; a clone taking its source's size, and a class
 * that is no CSI driver said without a call; a snapshot offered only where
 * snapshots are served; a volume bound by name, its mismatches and "Match the
 * volume"; the switch to an existing volume asking first; the size's server
 * error on its field. HPA: a Deployment picked (the name follows it), a
 * container without a request, no metrics API, an owned ReplicaSet and a
 * second autoscaler warned about, scaling to 0 refused before the call, a
 * server error on a field. Claim templates: default, none and a named class.
 * Both pages open from a direct link.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, provide, reactive, type Component } from 'vue'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import type { ApplyManifestResponse } from '@/services/adapters/types'

const lists: Record<string, Record<string, unknown>[]> = {}
const objects: Record<string, Record<string, unknown>> = {}
const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  listResources: vi.fn(async (request: { resourceType: string }) => ({ items: lists[request.resourceType] ?? [] })),
  getResource: vi.fn(async (request: { resourceType: string; name: string }) => {
    const object = objects[`${request.resourceType}/${request.name}`]
    if (!object) throw new Error('not found')
    return { object }
  }),
  applyManifest: vi.fn(),
}
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => scout }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => ({ success: vi.fn(), error: vi.fn(), info: vi.fn() }) }))
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...(await importOriginal<typeof import('@/composables/usePlatform')>()),
  isDesktopMode: () => true,
}))
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ isLive: true, getCluster: () => ({ context: 'prod', version: 'v1.35.0' }) }),
}))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => reactive({ namespace: 'team-a', namespaces: ['team-a'] }) }))
const confirm = vi.fn(async () => 'cancel')
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({ registerLayer: () => {}, unregisterLayer: () => {} }),
}))
// Menus open in portals; rows of buttons stand in for them.
vi.mock('@/components/ChoiceMenu.vue', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  return {
    default: define({
      props: { modelValue: { type: String, default: '' }, options: { type: Array, required: true }, name: { type: String, required: true } },
      emits: ['update:modelValue'],
      setup: (props, { emit }) => () => render('div', { 'data-testid': `choice-${props.name}`, 'data-value': props.modelValue },
        (props.options as { value: string; label: string }[]).map(option =>
          render('button', { 'data-option': option.value, onClick: () => emit('update:modelValue', option.value) }, option.label))),
    }),
  }
})
vi.mock('@/components/SearchSelect.vue', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  return {
    default: define({
      inheritAttrs: false,
      props: { modelValue: { type: String, default: '' }, options: { type: Array, required: true }, open: Boolean },
      emits: ['update:modelValue', 'update:open'],
      setup: (props, { emit, attrs }) => () => render('div', { 'data-testid': attrs['data-testid'] }, [
        render('button', { 'data-open': '', onClick: () => emit('update:open', true) }, 'open'),
        ...(props.options as { value: string; label?: string }[]).map(option =>
          render('button', { 'data-option': option.value, onClick: () => emit('update:modelValue', option.value) }, option.label ?? option.value)),
      ]),
    }),
  }
})

const served = reactive({ snapshots: true, metrics: true })
const discovery = reactive({
  currentClusterId: 'prod',
  isReady: true,
  getResource: (name: string) => {
    if (name === 'snapshot.storage.k8s.io.volumesnapshots') return served.snapshots ? { name: 'volumesnapshots' } : null
    if (name === 'metrics.k8s.io.pods') return served.metrics ? { name: 'pods' } : null
    const known: Record<string, { group: string; version: string; kind: string }> = {
      persistentvolumeclaims: { group: '', version: 'v1', kind: 'PersistentVolumeClaim' },
      horizontalpodautoscalers: { group: 'autoscaling', version: 'v2', kind: 'HorizontalPodAutoscaler' },
    }
    const found = known[name]
    return found ? { name, ...found, namespaced: true, verbs: ['create', 'get'] } : null
  },
  resolveCreateKey: (name: string) => discovery.getResource(name),
})
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => discovery }))

import PvcCreatePage from '../createPage/PvcCreatePage.vue'
import HpaCreatePage from '../createPage/HpaCreatePage.vue'
import VolumeClaimTemplatesEditor from '../createWorkload/VolumeClaimTemplatesEditor.vue'
import CreateView from '../../views/CreateView.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { createDoc } from '../../createForm/formDoc'
import { usePickerList, PICKERS } from '../../composables/usePickerList'
import { parseManifest } from '@/lib/manifestYaml'

const mounted: VueWrapper[] = []

async function open(page: Component, kind: string, resource: string, group = '', version = 'v1'): Promise<VueWrapper> {
  const Host = defineComponent({
    render: () => h(page, {
      clusterId: 'prod', startNamespace: 'team-a',
      target: { group, version, kind, namespaced: true, resource },
    }),
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/c/:cluster/create/:resourceType', component: Host }, { path: '/:rest(.*)*', component: { render: () => null } }],
  })
  const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
  mounted.push(wrapper)
  await router.push(`/c/prod/create/${resource}?ns=team-a`)
  await flushPromises()
  return wrapper
}

const openPvc = () => open(PvcCreatePage, 'PersistentVolumeClaim', 'persistentvolumeclaims')
const openHpa = () => open(HpaCreatePage, 'HorizontalPodAutoscaler', 'horizontalpodautoscalers', 'autoscaling', 'v2')

const button = (wrapper: VueWrapper, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
const sent = () => parseManifest(scout.applyManifest.mock.calls[0][0].manifest as string) as { metadata: Record<string, unknown>; spec: Record<string, unknown> }
const choose = async (wrapper: VueWrapper | DOMWrapper<Element>, name: string, option: string) => {
  await wrapper.find(`[data-testid="choice-${name}"] [data-option="${option}"]`).trigger('click')
  await flushPromises()
}

const labelled = (wrapper: VueWrapper, text: string) => wrapper.findAll('label').find(l => l.text().replace('*', '').trim() === text)!

/** A picker by its label (the label sits in the picker's own block). */
function near(wrapper: VueWrapper, text: string) {
  return new DOMWrapper(labelled(wrapper, text).element.parentElement!)
}

/** A DocField by its label (the label sits in a header row of the field's block). */
function field(wrapper: VueWrapper, text: string) {
  return new DOMWrapper(labelled(wrapper, text).element.parentElement!.parentElement!)
}

async function pick(wrapper: VueWrapper, label: string, option: string): Promise<void> {
  await near(wrapper, label).find('[data-open]').trigger('click')
  await flushPromises()
  await near(wrapper, label).find(`[data-option="${option}"]`).trigger('click')
  await flushPromises()
}

async function create(wrapper: VueWrapper, answer: ApplyManifestResponse): Promise<void> {
  scout.applyManifest.mockResolvedValue(answer)
  await button(wrapper, 'Create').trigger('click')
  await flushPromises()
}

const created = (kind: string): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'v1', kind, name: 'data', namespace: 'team-a', status: 'SUCCESS', action: 'CREATED' }],
})

function refusal(kind: string, field: string, message: string): ApplyManifestResponse {
  return {
    success: false, status: 'FAILED', message: '',
    results: [{
      documentIndex: 0, apiVersion: 'v1', kind, name: 'data', namespace: 'team-a', status: 'FAILED',
      reason: 'Invalid', fieldErrors: [{ field, message, type: 'FieldValueInvalid' }],
    }],
  }
}

const defaultClass = (name: string, provisioner: string, mode = 'Immediate') => ({
  metadata: { name, annotations: { 'storageclass.kubernetes.io/is-default-class': 'true' } }, provisioner, volumeBindingMode: mode,
})

beforeEach(() => {
  scout.applyManifest = vi.fn()
  scout.getResource.mockClear()
  confirm.mockClear()
  served.snapshots = true
  served.metrics = true
  for (const key of Object.keys(lists)) delete lists[key]
  for (const key of Object.keys(objects)) delete objects[key]
  lists.storageclasses = [defaultClass('local-path', 'rancher.io/local-path', 'WaitForFirstConsumer')]
  objects['storageclasses/local-path'] = lists.storageclasses[0]
})

afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
})

describe('PvcCreatePage', () => {
  it('names the default class, says when its volume is made, and sends a claim left to it', async () => {
    const wrapper = await openPvc()
    expect(wrapper.find('[data-testid="choice-StorageClass"] [data-option="default"]').text()).toBe("The cluster's default class (local-path)")
    await vi.waitFor(() => expect(wrapper.find('[data-testid="storage-class-note"]').text()).toContain('when a pod first uses this claim'))
    await wrapper.find('input[placeholder="my-app"]').setValue('data')
    await wrapper.find('input[placeholder="10Gi"]').setValue('1Gi')
    await create(wrapper, created('PersistentVolumeClaim'))
    expect(sent().spec).toEqual({ accessModes: ['ReadWriteOnce'], resources: { requests: { storage: '1Gi' } } })
  })

  it('a clone takes its source\'s size; a class that is no CSI driver is said without asking for one', async () => {
    lists.persistentvolumeclaims = [{ metadata: { name: 'src' }, status: { phase: 'Bound' } }]
    objects['persistentvolumeclaims/src'] = {
      spec: { storageClassName: 'local-path', resources: { requests: { storage: '5Gi' } } }, status: { phase: 'Bound' },
    }
    const wrapper = await openPvc()
    await choose(wrapper, 'Source', 'clone')
    await pick(wrapper, 'PVC', 'src')
    await vi.waitFor(() => expect((wrapper.find('input[placeholder="10Gi"]').element as HTMLInputElement).value).toBe('5Gi'))
    expect(wrapper.findAll('[data-testid="pvc-source-note"]').map(n => n.text()))
      .toEqual(["This class's provisioner is not a CSI driver: it cannot clone or restore volumes."])
    expect(scout.getResource.mock.calls.some(([request]) => (request as { resourceType: string }).resourceType === 'csidrivers')).toBe(false)
    await wrapper.find('input[placeholder="my-app"]').setValue('copy')
    await create(wrapper, created('PersistentVolumeClaim'))
    expect(sent().spec.dataSource).toEqual({ kind: 'PersistentVolumeClaim', name: 'src' })
  })

  it('offers a restore of a snapshot only where snapshots are served', async () => {
    const wrapper = await openPvc()
    expect(wrapper.find('[data-testid="choice-Source"] [data-option="snapshot"]').exists()).toBe(true)
    wrapper.unmount()
    mounted.splice(0)
    served.snapshots = false
    const without = await openPvc()
    expect(without.find('[data-testid="choice-Source"] [data-option="snapshot"]').exists()).toBe(false)
  })

  it('binds a volume by name: says why it would not bind, and "Match the volume" makes it fit', async () => {
    lists.persistentvolumes = [{ metadata: { name: 'pv-1' }, status: { phase: 'Available' } }]
    objects['persistentvolumes/pv-1'] = {
      metadata: { name: 'pv-1' }, spec: { capacity: { storage: '2Gi' }, accessModes: ['ReadWriteOnce'] }, status: { phase: 'Available' },
    }
    const wrapper = await openPvc()
    await choose(wrapper, 'Volume', 'existing')
    await wrapper.find('input[placeholder="10Gi"]').setValue('5Gi')
    await pick(wrapper, 'PersistentVolume', 'pv-1')
    await vi.waitFor(() => expect(wrapper.findAll('[data-testid="pvc-volume-note"]').map(n => n.text())).toEqual([
      "The volume's class is none; this claim's is local-path.",
      'The volume holds 2Gi; this claim asks for 5Gi.',
    ]))
    // Bound by name: the volume is not made, so the hint about when it is made goes.
    expect(wrapper.find('[data-testid="storage-class-note"]').exists()).toBe(false)
    await wrapper.find('[data-testid="pvc-match-volume"]').trigger('click')
    await flushPromises()
    expect(wrapper.findAll('[data-testid="pvc-volume-note"]')).toHaveLength(0)
    await wrapper.find('input[placeholder="my-app"]').setValue('data')
    await create(wrapper, created('PersistentVolumeClaim'))
    expect(sent().spec).toEqual({ accessModes: ['ReadWriteOnce'], resources: { requests: { storage: '2Gi' } }, storageClassName: '', volumeName: 'pv-1' })
  })

  it('asks before a switch to an existing volume removes the source, and switches when told to', async () => {
    lists.persistentvolumeclaims = [{ metadata: { name: 'src' } }]
    const wrapper = await openPvc()
    await choose(wrapper, 'Source', 'clone')
    await pick(wrapper, 'PVC', 'src')
    await choose(wrapper, 'Volume', 'existing')
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="pvc-source"]').exists()).toBe(true)
    confirm.mockResolvedValueOnce('confirm')
    await choose(wrapper, 'Volume', 'existing')
    expect(wrapper.find('[data-testid="pvc-source"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="pvc-volume"]').exists()).toBe(true)
    await wrapper.find('input[placeholder="my-app"]').setValue('data')
    await wrapper.find('input[placeholder="10Gi"]').setValue('1Gi')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    // The source went with the switch; the volume to bind is asked for.
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(near(wrapper, 'PersistentVolume').text()).toContain('Required')
  })

  it('puts the size\'s server error, spelled spec.resources[storage], on the size field', async () => {
    const wrapper = await openPvc()
    await wrapper.find('input[placeholder="my-app"]').setValue('data')
    await wrapper.find('input[placeholder="10Gi"]').setValue('1Gi')
    await create(wrapper, refusal('PersistentVolumeClaim', 'spec.resources[storage]', 'exceeded quota'))
    expect(field(wrapper, 'Size').text()).toContain('exceeded quota')
    expect(wrapper.find('[data-testid="create-errors"]').exists()).toBe(false)
  })
})

describe('HpaCreatePage', () => {
  const deployment = (containers: unknown[], replicas = 2) => ({ metadata: { name: 'web' }, spec: { replicas, template: { spec: { containers } } } })

  it('scales a Deployment picked from the list; the name follows it; a container without a request is said', async () => {
    lists.deployments = [{ metadata: { name: 'web' } }]
    objects['deployments/web'] = deployment([{ name: 'app', resources: { requests: { cpu: '100m' } } }, { name: 'log' }])
    const wrapper = await openHpa()
    await pick(wrapper, 'Deployment', 'web')
    expect((wrapper.find('input[placeholder="my-app"]').element as HTMLInputElement).value).toBe('web')
    await vi.waitFor(() => expect(wrapper.find('[data-testid="hpa-metric-note"]').text()).toMatch(/Containers without a cpu request: log/))
    expect(wrapper.text()).toContain('Now 2 replicas.')
    await field(wrapper, 'Max replicas').find('input').setValue('5')
    await create(wrapper, created('HorizontalPodAutoscaler'))
    expect(sent().spec).toEqual({
      scaleTargetRef: { apiVersion: 'apps/v1', kind: 'Deployment', name: 'web' },
      metrics: [{ type: 'Resource', resource: { name: 'cpu', target: { type: 'Utilization', averageUtilization: 80 } } }],
      maxReplicas: 5,
    })
  })

  it('warns of a cluster with no metrics API', async () => {
    served.metrics = false
    const wrapper = await openHpa()
    expect(wrapper.find('[data-testid="hpa-metric-note"]').text()).toContain('serves no metrics API')
  })

  it('warns of a ReplicaSet a Deployment owns, and of another autoscaler on the target', async () => {
    const owned = { metadata: { name: 'web-1', ownerReferences: [{ kind: 'Deployment', name: 'web', controller: true }] }, spec: { replicas: 1 } }
    lists.replicasets = [owned]
    objects['replicasets/web-1'] = { ...owned, spec: { replicas: 1, template: { spec: { containers: [] } } } }
    lists.horizontalpodautoscalers = [{ metadata: { name: 'old' }, spec: { scaleTargetRef: { kind: 'ReplicaSet', name: 'web-1' } } }]
    const wrapper = await openHpa()
    await choose(wrapper, 'Target kind', 'ReplicaSet')
    await pick(wrapper, 'ReplicaSet', 'web-1')
    await vi.waitFor(() => expect(wrapper.findAll('[data-testid="hpa-target-note"]').map(n => n.text())).toEqual([
      expect.stringContaining('belongs to Deployment web'),
      'HorizontalPodAutoscaler old already scales this ReplicaSet: two autoscalers on one target fight.',
    ]))
  })

  it('says a target is not here once: at the picker when the list was read, under the target when it was not', async () => {
    lists.deployments = [{ metadata: { name: 'web' } }]
    const wrapper = await openHpa()
    await near(wrapper, 'Deployment').find('[data-open]').trigger('click')
    await flushPromises()
    // Typed: a name the namespace does not hold.
    near(wrapper, 'Deployment').findComponent({ name: 'SearchSelect' }).vm.$emit('update:modelValue', 'gone')
    await flushPromises()
    await vi.waitFor(() => expect(near(wrapper, 'Deployment').text()).toContain('"gone" is not here'))
    expect(wrapper.find('[data-testid="hpa-target-note"]').exists()).toBe(false)
  })

  it('refuses scaling to 0 with only a CPU metric before any call', async () => {
    const wrapper = await openHpa()
    await wrapper.find('input[placeholder="my-app"]').setValue('web')
    await field(wrapper, 'Min replicas').find('input').setValue('0')
    await field(wrapper, 'Max replicas').find('input').setValue('3')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(field(wrapper, 'Min replicas').text()).toContain('Scaling to 0 needs an Object or External metric')
  })

  it('puts a server error on its field', async () => {
    lists.deployments = [{ metadata: { name: 'web' } }]
    const wrapper = await openHpa()
    await pick(wrapper, 'Deployment', 'web')
    await field(wrapper, 'Max replicas').find('input').setValue('3')
    await create(wrapper, refusal('HorizontalPodAutoscaler', 'spec.metrics[0].resource.target.averageUtilization', 'must be greater than 0'))
    expect(field(wrapper, 'Utilization, %').text()).toContain('must be greater than 0')
  })
})

describe('the create pages from a link', () => {
  it.each([
    ['persistentvolumeclaims', 'Create PersistentVolumeClaim'],
    ['horizontalpodautoscalers', 'Create HorizontalPodAutoscaler'],
  ])('/create/%s opens its page', async (resource, title) => {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/c/:cluster/create/:resourceType', component: CreateView }, { path: '/:rest(.*)*', component: { render: () => null } }],
    })
    const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
    mounted.push(wrapper)
    await router.push(`/c/prod/create/${resource}?ns=team-a`)
    await flushPromises()
    expect(wrapper.find('h1').text()).toBe(title)
  })
})

describe('VolumeClaimTemplatesEditor', () => {
  function mountTemplates() {
    const doc = reactive(createDoc({ spec: { volumeClaimTemplates: [{ metadata: { name: 'data' }, spec: { accessModes: ['ReadWriteOnce'] } }] } }))
    const Host = defineComponent({
      setup() {
        provide(FORM_DOC, { doc, source: () => null })
        const classes = usePickerList('prod', { value: 'team-a' } as never, PICKERS.storageClasses)
        return () => h(VolumeClaimTemplatesEditor, { storageClasses: classes })
      },
    })
    const wrapper = mount(Host, { attachTo: document.body })
    mounted.push(wrapper)
    return { wrapper, className: () => (doc.object.spec as { volumeClaimTemplates: { spec: { storageClassName?: string } }[] }).volumeClaimTemplates[0].spec.storageClassName }
  }

  it('leaves the class to the default, sets none, and names one picked', async () => {
    const { wrapper, className } = mountTemplates()
    await flushPromises()
    expect(wrapper.find('[data-option="default"]').text()).toBe("The cluster's default class (local-path)")
    expect(className()).toBeUndefined()
    await choose(wrapper, 'StorageClass', 'none')
    expect(className()).toBe('')
    await choose(wrapper, 'StorageClass', 'named')
    expect(className()).toBeUndefined()
    await wrapper.find('[data-testid="storage-class"] [data-open]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="storage-class"] [data-option="local-path"]').trigger('click')
    await flushPromises()
    expect(className()).toBe('local-path')
    await choose(wrapper, 'StorageClass', 'default')
    expect(className()).toBeUndefined()
    // A template's pod is its own consumer: no hint about when the volume is made.
    expect(wrapper.find('[data-testid="storage-class-note"]').exists()).toBe(false)
  })
})
