/**
 * TenancyCreatePages.test.ts — the Namespace, ServiceAccount and
 * StorageClass create pages, opened through CreateView. Namespace: Pod
 * Security by the preset and the policy boxes — the preview shows three
 * documents, the namespace goes alone and the policies in a second call; a
 * denial to create NetworkPolicies blocks Create at the box until it is
 * unticked, Cmd+Enter through the key layer included, is dropped at once
 * when the name changes and asked again after an identity change; Open in
 * YAML asks about a namespace that exists or could not be checked, not about
 * a new one, and refuses without a name, saying why at the box; the server's
 * cause on a level label lands at its choice, on a version label on Labels;
 * the boxes are locked during a create and a reload asks until it ends, even
 * after leaving (Server); the leave question names the policies; a dry-run
 * that warns stops the create, shows the warnings above the buttons until the
 * text changes, and Cmd+Enter then creates anyway.
 * ServiceAccount: a pull Secret picked, the token off, an AWS role.
 * StorageClass: a CSI driver picked, parameters copied from a class of that
 * driver, the default named and then warned about.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, h, reactive } from 'vue'
import { DOMWrapper, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView } from 'vue-router'
import type { ApiResource, ApplyManifestResponse } from '@/services/adapters/types'

const lists: Record<string, Record<string, unknown>[]> = {}
const objects: Record<string, Record<string, unknown>> = {}
const denied = new Set<string>()
const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  checkCreateAccess: vi.fn(async (request: { resource: string }) => ({ allowed: !denied.has(request.resource), reason: '' })),
  listResources: vi.fn(async (request: { resourceType: string }) => ({ items: lists[request.resourceType] ?? [] })),
  getResource: vi.fn(async (request: { resourceType: string; name: string }) => {
    const object = objects[`${request.resourceType}/${request.name}`]
    if (!object) throw new Error('not found')
    return { object }
  }),
  applyManifest: vi.fn(),
}
const notify = { success: vi.fn(), error: vi.fn(), info: vi.fn() }
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => scout }))
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => notify }))
// Desktop has no reload question; one test runs as Server.
const platform = { desktop: true }
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...(await importOriginal<typeof import('@/composables/usePlatform')>()),
  isDesktopMode: () => platform.desktop,
}))
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ isLive: true, clusters: [], getCluster: () => ({ version: 'v1.30.4-eks-a737599' }) }),
}))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => reactive({ namespace: 'team-a', namespaces: ['team-a'] }) }))
const confirm = vi.fn(async () => 'cancel')
const notice = vi.fn()
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm, notice }) }))
// The page's key layer, kept to press Cmd+Enter through it.
const layers: { handlers: Map<string, (event: KeyboardEvent) => unknown> }[] = []
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({ registerLayer: (layer: (typeof layers)[number]) => layers.push(layer), unregisterLayer: () => {} }),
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
vi.mock('@/components/ui/dropdown-menu', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  const pass = define({ setup: (_, { slots }) => () => render('div', slots.default?.()) })
  return {
    DropdownMenu: pass,
    DropdownMenuTrigger: pass,
    DropdownMenuContent: pass,
    DropdownMenuItem: define({
      emits: ['select'],
      setup: (_, { slots, emit }) => () => render('button', { 'data-menu-item': '', onClick: () => emit('select') }, slots.default?.()),
    }),
  }
})

const api = (group: string, version: string, name: string, kind: string, namespaced: boolean): ApiResource =>
  ({ group, version, kind, name, namespaced, verbs: ['get', 'list', 'watch', 'create'] })
const RESOURCES = [
  api('', 'v1', 'namespaces', 'Namespace', false),
  api('', 'v1', 'serviceaccounts', 'ServiceAccount', true),
  api('storage.k8s.io', 'v1', 'storageclasses', 'StorageClass', false),
]
const discovery = reactive({
  currentClusterId: 'prod',
  isReady: true,
  resources: new Map(RESOURCES.map(r => [r.group ? `${r.group}.${r.name}` : r.name, r])),
  getResource: (name: string) => RESOURCES.find(r => r.name === name || `${r.group}.${r.name}` === name) ?? null,
  resolveCreateKey: (name: string) => discovery.getResource(name),
})
vi.mock('@/stores/discoveryStore', async importOriginal => ({
  ...(await importOriginal<typeof import('@/stores/discoveryStore')>()),
  useDiscoveryStore: () => discovery,
}))

import CreateView from '../../views/CreateView.vue'
import { parseAllManifests, parseManifest } from '@/lib/manifestYaml'

const mounted: VueWrapper[] = []

async function open(resourceType: string): Promise<VueWrapper> {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/c/:cluster/create/:resourceType', component: CreateView }, { path: '/:rest(.*)*', component: { render: () => null } }],
  })
  const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
  mounted.push(wrapper)
  await router.push(`/c/prod/create/${resourceType}?ns=team-a`)
  await flushPromises()
  return wrapper
}

const button = (wrapper: VueWrapper | DOMWrapper<Element>, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!
const docsOf = (call: number) =>
  parseAllManifests(scout.applyManifest.mock.calls[call][0].manifest as string)
    .map(doc => doc.toJSON() as { metadata: Record<string, unknown> } & Record<string, unknown>)

async function typeName(wrapper: VueWrapper, name: string): Promise<void> {
  await wrapper.find('input[placeholder="my-app"]').setValue(name)
  await flushPromises()
}

async function click(wrapper: VueWrapper, testId: string): Promise<void> {
  await wrapper.find(`[data-testid="${testId}"]`).trigger('click')
  await flushPromises()
}

const createdAs = (kind: string, name: string): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'v1', kind, name, namespace: '', status: 'SUCCESS', action: 'CREATED' }],
})

beforeEach(() => {
  scout.applyManifest = vi.fn()
  scout.getResource.mockClear()
  scout.checkCreateAccess.mockClear()
  confirm.mockReset()
  confirm.mockResolvedValue('cancel')
  notice.mockReset()
  for (const spy of Object.values(notify)) spy.mockReset()
  denied.clear()
  layers.length = 0
  platform.desktop = true
  for (const key of Object.keys(lists)) delete lists[key]
  for (const key of Object.keys(objects)) delete objects[key]
})

afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
})

describe('NamespaceCreatePage', () => {
  it('previews three documents, creates the namespace alone and the policies after it', async () => {
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    await click(wrapper, 'pod-security-preset')
    await click(wrapper, 'deny-ingress')
    await click(wrapper, 'allow-same-namespace')

    await button(wrapper, 'Preview').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="create-preview"]').text().match(/kind: NetworkPolicy/g)).toHaveLength(2)
    await button(wrapper, 'Back to form').trigger('click')
    await flushPromises()

    scout.applyManifest.mockResolvedValueOnce(createdAs('Namespace', 'team-b')).mockResolvedValueOnce(createdAs('Namespace', 'team-b'))
      .mockResolvedValueOnce({
        success: true, status: 'SUCCESS', message: '',
        results: ['default-deny-ingress', 'allow-same-namespace'].map((name, index) => ({
          documentIndex: index, apiVersion: 'networking.k8s.io/v1', kind: 'NetworkPolicy', name, namespace: 'team-b',
          status: 'SUCCESS', action: 'CREATED',
        })),
      })
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()

    expect(scout.applyManifest).toHaveBeenCalledTimes(3)
    const [namespace] = docsOf(1)
    expect(docsOf(1)).toHaveLength(1)
    expect(namespace).toEqual({
      apiVersion: 'v1', kind: 'Namespace',
      metadata: {
        name: 'team-b',
        labels: {
          'pod-security.kubernetes.io/enforce': 'baseline',
          'pod-security.kubernetes.io/warn': 'restricted',
          'pod-security.kubernetes.io/audit': 'restricted',
        },
      },
    })
    expect(docsOf(2).map(doc => doc.metadata)).toEqual([
      { name: 'default-deny-ingress', namespace: 'team-b' }, { name: 'allow-same-namespace', namespace: 'team-b' },
    ])
    expect(notify.success).toHaveBeenCalledWith(
      'Created Namespace team-b', 'with NetworkPolicy default-deny-ingress, NetworkPolicy allow-same-namespace')
  })

  it('blocks Create at the box while NetworkPolicies would be refused, until it is unticked', async () => {
    denied.add('networkpolicies')
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    await click(wrapper, 'deny-ingress')
    await vi.waitFor(() => expect(wrapper.find('[data-testid="deny-ingress-blocked"]').exists()).toBe(true))
    expect(wrapper.find('[data-testid="deny-ingress-blocked"]').text()).toBe(
      "You don't have permission to create NetworkPolicies in team-b. Uncheck to create the namespace without them.")
    expect(wrapper.find('[data-testid="create-submit"]').attributes('disabled')).toBeDefined()
    expect(button(wrapper, 'Preview').attributes('disabled')).toBeUndefined()
    expect(wrapper.find('[data-testid="create-open-yaml"]').attributes('disabled')).toBeUndefined()

    await click(wrapper, 'deny-ingress')
    expect(wrapper.find('[data-testid="deny-ingress-blocked"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="create-submit"]').attributes('disabled')).toBeUndefined()
  })

  it('asks before Open in YAML about a namespace that exists, and not about a new one', async () => {
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    await wrapper.find('[data-testid="pod-security-preset"]').trigger('click')
    await click(wrapper, 'deny-ingress')

    objects['namespaces/team-b'] = { metadata: { name: 'team-b' } }
    await click(wrapper, 'create-open-yaml')
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({
      title: 'team-b already exists',
      message: 'In Deploy the policies would be added to it and its labels changed.',
      resourceNames: ['NetworkPolicy default-deny-ingress'],
    }))
    expect(wrapper.find('[data-testid="pod-security"]').exists()).toBe(true)

    // Gone meanwhile: read fresh, nothing asked, Deploy opens.
    delete objects['namespaces/team-b']
    confirm.mockClear()
    await click(wrapper, 'create-open-yaml')
    expect(confirm).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="pod-security"]').exists()).toBe(false)
  })

  it('asks carefully when the namespace could not be checked', async () => {
    scout.getResource.mockRejectedValueOnce(Object.assign(new Error('forbidden'), { code: 7 }))
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    await click(wrapper, 'deny-ingress')
    await click(wrapper, 'create-open-yaml')
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({
      title: 'Could not check whether team-b exists', message: 'If it does, Deploy adds the policies to it.',
    }))
  })

  it('puts the server cause of a level label at its choice and of a version label on Labels', async () => {
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    await click(wrapper, 'pod-security-preset')
    scout.applyManifest.mockResolvedValue({
      success: false, status: 'FAILED', message: '',
      results: [{
        documentIndex: 0, apiVersion: 'v1', kind: 'Namespace', name: 'team-b', namespace: '', status: 'FAILED', reason: 'Invalid',
        fieldErrors: [
          { field: 'metadata.labels[pod-security.kubernetes.io/enforce]', message: 'must be one of privileged, baseline, restricted', type: 'FieldValueInvalid' },
          { field: 'metadata.labels[pod-security.kubernetes.io/enforce-version]', message: 'must be "latest" or "v1.x"', type: 'FieldValueInvalid' },
        ],
      }],
    })
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="pod-security-enforce"]').text()).toContain('must be one of privileged, baseline, restricted')
    expect(wrapper.text()).toContain('pod-security.kubernetes.io/enforce-version: must be "latest" or "v1.x"')
  })

  it('refuses Open in YAML with the box ticked and no name, saying why at the box', async () => {
    const wrapper = await open('namespaces')
    await click(wrapper, 'deny-ingress')
    await click(wrapper, 'create-open-yaml')
    expect(wrapper.find('[data-testid="deny-ingress-yaml"]').text()).toBe('Name the namespace first: the policies are created in it.')
    expect(confirm).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="pod-security"]').exists()).toBe(true)
    await typeName(wrapper, 'team-b')
    expect(wrapper.find('[data-testid="deny-ingress-yaml"]').exists()).toBe(false)
  })

  it('ignores Cmd+Enter while the box blocks Create', async () => {
    denied.add('networkpolicies')
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    await click(wrapper, 'deny-ingress')
    await vi.waitFor(() => expect(wrapper.find('[data-testid="deny-ingress-blocked"]').exists()).toBe(true))
    layers.at(-1)!.handlers.get('*')!(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true }))
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
  })

  it('drops the permission answer at once when the name changes, and asks again after an identity change', async () => {
    denied.add('networkpolicies')
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    await click(wrapper, 'deny-ingress')
    await vi.waitFor(() => expect(wrapper.find('[data-testid="deny-ingress-blocked"]').exists()).toBe(true))
    await typeName(wrapper, 'team-c')
    expect(wrapper.find('[data-testid="deny-ingress-blocked"]').exists()).toBe(false)
    await vi.waitFor(() => expect(wrapper.find('[data-testid="deny-ingress-blocked"]').text()).toContain('in team-c'))

    const asked = scout.checkCreateAccess.mock.calls.length
    window.dispatchEvent(new CustomEvent('vorp:connection-recover', { detail: { reason: 'identity' } }))
    await vi.waitFor(() => expect(scout.checkCreateAccess.mock.calls.length).toBeGreaterThan(asked))
    expect(scout.checkCreateAccess.mock.calls.at(-1)![0]).toMatchObject({ resource: 'networkpolicies', namespace: 'team-c' })
  })

  it('locks the boxes and asks before a reload until the create ends, even after leaving', async () => {
    platform.desktop = false
    confirm.mockResolvedValue('confirm')
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    await click(wrapper, 'deny-ingress')
    let finish: (answer: ApplyManifestResponse) => void = () => {}
    scout.applyManifest.mockResolvedValueOnce(createdAs('Namespace', 'team-b'))
      .mockReturnValueOnce(new Promise<ApplyManifestResponse>(resolve => { finish = resolve }))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="deny-ingress"]').attributes('disabled')).toBeDefined()

    const reload = () => {
      const event = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(event)
      return event.defaultPrevented
    }
    expect(reload()).toBe(true)
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="pod-security"]').exists()).toBe(false)
    expect(reload()).toBe(true)

    scout.applyManifest.mockResolvedValueOnce({ success: true, status: 'SUCCESS', message: '', results: [] })
    finish(createdAs('Namespace', 'team-b'))
    await flushPromises()
    expect(scout.applyManifest).toHaveBeenCalledTimes(3)
    expect(reload()).toBe(false)
  })

  it('waits for the leave question before going to the new object, and Stay goes there', async () => {
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    let answer: (value: string) => void = () => {}
    confirm.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    let finish: (response: ApplyManifestResponse) => void = () => {}
    scout.applyManifest.mockResolvedValueOnce(createdAs('Namespace', 'team-b'))
      .mockReturnValueOnce(new Promise<ApplyManifestResponse>(resolve => { finish = resolve }))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    finish(createdAs('Namespace', 'team-b'))
    await flushPromises()
    const router = wrapper.vm.$router
    expect(router.currentRoute.value.path).toBe('/c/prod/create/namespaces')
    answer('cancel')
    await flushPromises()
    expect(router.currentRoute.value.path).toBe('/c/prod/namespaces/team-b')
  })

  it('a dry-run that warns stops: the warnings above the buttons, then Create anyway by Cmd+Enter', async () => {
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    const warned = createdAs('Namespace', 'team-b')
    warned.results![0].warnings = ['metadata.labels: this label is deprecated']
    scout.applyManifest.mockResolvedValueOnce(warned)
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()

    expect(scout.applyManifest).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="create-cluster-warnings"]').text()).toContain(
      'Namespace/team-b: metadata.labels: this label is deprecated')
    expect(wrapper.find('[data-testid="create-submit"]').text()).toContain('Create anyway')

    scout.applyManifest.mockResolvedValue(createdAs('Namespace', 'team-b'))
    layers.at(-1)!.handlers.get('*')!(new KeyboardEvent('keydown', { key: 'Enter', metaKey: true }))
    await flushPromises()
    expect(scout.applyManifest.mock.calls.map(call => call[0].dryRun)).toEqual([true, true, false])
    expect(wrapper.vm.$router.currentRoute.value.path).toBe('/c/prod/namespaces/team-b')
  })

  it('a create ending while the leave question is open queues its notice before going anywhere', async () => {
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    let answer: (value: string) => void = () => {}
    confirm.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    let finish: (response: ApplyManifestResponse) => void = () => {}
    scout.applyManifest.mockResolvedValueOnce(createdAs('Namespace', 'team-b'))
      .mockReturnValueOnce(new Promise<ApplyManifestResponse>(resolve => { finish = resolve }))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    await button(wrapper, 'Cancel').trigger('click') // the leave question opens and stays open
    await flushPromises()
    const written = createdAs('Namespace', 'team-b')
    written.results![0].warnings = ['only on write']
    finish(written)
    await flushPromises()

    // Queued while the question is open (the store shows it once that closes)
    expect(notice).toHaveBeenCalledTimes(1)
    expect(notice.mock.calls[0][0]).toMatchObject({
      clusterId: 'prod', title: 'The cluster warned while creating', clusterWarnings: ['Namespace/team-b: only on write'],
    })
    expect(wrapper.vm.$router.currentRoute.value.path).toBe('/c/prod/create/namespaces')
    answer('cancel')
    await flushPromises()
    expect(wrapper.vm.$router.currentRoute.value.path).toBe('/c/prod/namespaces/team-b')
  })

  it('an edit after the warnings hides them and asks again', async () => {
    const wrapper = await open('namespaces')
    await typeName(wrapper, 'team-b')
    const warned = createdAs('Namespace', 'team-b')
    warned.results![0].warnings = ['w']
    scout.applyManifest.mockResolvedValue(warned)
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="create-cluster-warnings"]').exists()).toBe(true)

    await typeName(wrapper, 'team-c')
    expect(wrapper.find('[data-testid="create-cluster-warnings"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="create-submit"]').text()).not.toContain('anyway')
  })

  it('names the policies in the leave question', async () => {
    const wrapper = await open('namespaces')
    await click(wrapper, 'deny-ingress')
    await button(wrapper, 'Cancel').trigger('click')
    await flushPromises()
    expect(confirm).toHaveBeenCalledWith(expect.objectContaining({
      resourceNames: ['Namespace (unnamed)', 'NetworkPolicy default-deny-ingress'],
    }))
  })
})

describe('ServiceAccountCreatePage', () => {
  it('sends a pull Secret picked, the token off and an AWS role guessed from the version', async () => {
    lists.secrets = [{ metadata: { name: 'registry' } }]
    const wrapper = await open('serviceaccounts')
    await typeName(wrapper, 'app')
    await wrapper.find('[data-testid="choice-Mount the API token"] [data-option="no"]').trigger('click')
    await click(wrapper, 'add-pull-secret')
    const picker = wrapper.find('[data-testid="sa-pull-secrets"]')
    await picker.find('[data-open]').trigger('click')
    await flushPromises()
    await picker.find('[data-option="registry"]').trigger('click')
    expect(wrapper.find('[data-testid="choice-Cloud identity"]').attributes('data-value')).toBe('aws')
    await wrapper.find('[data-testid="sa-identity-value"]').setValue('arn:aws:iam::123456789012:role/app')
    scout.applyManifest.mockResolvedValue(createdAs('ServiceAccount', 'app'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(parseManifest(scout.applyManifest.mock.calls[0][0].manifest as string)).toEqual({
      apiVersion: 'v1', kind: 'ServiceAccount',
      metadata: { name: 'app', namespace: 'team-a', annotations: { 'eks.amazonaws.com/role-arn': 'arn:aws:iam::123456789012:role/app' } },
      automountServiceAccountToken: false,
      imagePullSecrets: [{ name: 'registry' }],
    })
  })
})

describe('StorageClassCreatePage', () => {
  it('takes a CSI driver, copies its class parameters, and warns of a second default', async () => {
    lists.csidrivers = [{ metadata: { name: 'hostpath.csi.k8s.io' } }]
    lists.storageclasses = [
      { metadata: { name: 'local-path', annotations: { 'storageclass.kubernetes.io/is-default-class': 'true' } }, provisioner: 'rancher.io/local-path' },
      { metadata: { name: 'csi-hostpath' }, provisioner: 'hostpath.csi.k8s.io' },
    ]
    objects['storageclasses/csi-hostpath'] = { ...lists.storageclasses[1], parameters: { kind: 'fs' } }
    const wrapper = await open('storage.k8s.io.storageclasses')
    await typeName(wrapper, 'fast')
    await wrapper.find('[data-testid="sc-provisioner-select"] [data-option="hostpath.csi.k8s.io"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-testid="sc-parameters"] [data-copy="csi-hostpath"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="sc-default-note"]').text()).toBe('The default class now: local-path.')
    await click(wrapper, 'sc-default-switch')
    expect(wrapper.find('[data-testid="sc-default-note"]').text()).toBe(
      'local-path is the default class already. With two, PVCs without a class get the newest one.')
    scout.applyManifest.mockResolvedValue(createdAs('StorageClass', 'fast'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(parseManifest(scout.applyManifest.mock.calls[0][0].manifest as string)).toEqual({
      apiVersion: 'storage.k8s.io/v1', kind: 'StorageClass',
      metadata: { name: 'fast', annotations: { 'storageclass.kubernetes.io/is-default-class': 'true' } },
      provisioner: 'hostpath.csi.k8s.io',
      parameters: { kind: 'fs' },
      volumeBindingMode: 'WaitForFirstConsumer',
    })
  })
})
