/**
 * DataCreatePages.test.ts — the ConfigMap and Secret create pages mounted in a
 * router, and the create page's view: a direct link opens the kind's page;
 * keys typed and read from files land in data or binaryData; a bad key blocks
 * Create; a server error on a key lands on its row and an edit drops it; the
 * sent text reads back to the same values (CRLF, NUL, YAML 1.1 words…); a
 * Secret's values are masked in the preview, sent as typed and never put in a
 * notification; a type switch that drops values asks first; a server error on
 * data[tls.key] lands on the key's field; values over the API server's limit
 * and a manifest over the hub's are refused before any call.
 */
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { defineComponent, effectScope, h, reactive, type Component } from 'vue'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createMemoryHistory, createRouter, RouterView, type Router } from 'vue-router'
import type { ApplyManifestResponse } from '@/services/adapters/types'

const scout = {
  getResourceSchema: vi.fn(async () => { throw new Error('Unimplemented') }),
  checkCreateAccess: vi.fn(async () => ({ allowed: true, reason: '' })),
  applyManifest: vi.fn(),
}
vi.mock('@/services/scoutClient', () => ({ useScoutClient: () => scout }))
const notify = { success: vi.fn(), error: vi.fn(), info: vi.fn() }
vi.mock('@/composables/useNotifications', () => ({ useNotifications: () => notify }))
vi.mock('@/composables/usePlatform', async importOriginal => ({
  ...(await importOriginal<typeof import('@/composables/usePlatform')>()),
  isDesktopMode: () => true,
}))
vi.mock('@/stores/clustersStore', () => ({
  useClustersStore: () => ({ isLive: true, getCluster: () => ({ context: 'prod', version: 'v1.30.0' }) }),
}))
vi.mock('@/stores/contextStore', () => ({ useContextStore: () => reactive({ namespace: 'team-a', namespaces: ['team-a'] }) }))
const confirm = vi.fn(async () => 'cancel')
vi.mock('@/stores/actionDialogsStore', () => ({ useActionDialogsStore: () => ({ confirm }) }))
vi.mock('@/composables/keyboard/useKeyboardManager', () => ({
  useKeyboardManager: () => ({ registerLayer: () => {}, unregisterLayer: () => {} }),
}))
const discovery = reactive({
  currentClusterId: 'prod',
  isReady: true,
  getResource: (name: string) => {
    const kind = { secrets: 'Secret', configmaps: 'ConfigMap' }[name]
    return kind ? { name, group: '', version: 'v1', kind, namespaced: true, verbs: ['create', 'get'] } : undefined
  },
  resolveCreateKey: (name: string) => discovery.getResource(name) ?? null,
})
vi.mock('@/stores/discoveryStore', () => ({ useDiscoveryStore: () => discovery }))
// The menu opens in a portal; a row of buttons stands in for it.
vi.mock('@/components/ChoiceMenu.vue', async () => {
  const { defineComponent: define, h: render } = await import('vue')
  return {
    default: define({
      props: { modelValue: { type: String, default: '' }, options: { type: Array, required: true }, name: { type: String, required: true } },
      emits: ['update:modelValue'],
      setup: (props, { emit }) => () => render('div', { 'data-testid': `choice-${props.name}` },
        (props.options as { value: string; label: string }[]).map(option =>
          render('button', { 'data-option': option.value, onClick: () => emit('update:modelValue', option.value) }, option.label))),
    }),
  }
})

import ConfigMapCreatePage from '../createPage/ConfigMapCreatePage.vue'
import SecretCreatePage from '../createPage/SecretCreatePage.vue'
import CreateView from '../../views/CreateView.vue'
import { parseManifest } from '@/lib/manifestYaml'
import { useConfigMapForm } from '../../composables/useConfigMapForm'
import { writeText } from '../../createForm/formDoc'
import { newRow } from '../../createForm/dataRows'

const mounted: VueWrapper[] = []

async function open(page: Component, kind: 'ConfigMap' | 'Secret'): Promise<{ wrapper: VueWrapper; router: Router }> {
  const resource = `${kind.toLowerCase()}s`
  const Host = defineComponent({
    render: () => h(page, {
      clusterId: 'prod', startNamespace: 'team-a',
      target: { group: '', version: 'v1', kind, namespaced: true, resource },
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
  return { wrapper, router }
}

const button = (wrapper: VueWrapper, text: string) => wrapper.findAll('button').find(b => b.text().startsWith(text))!

async function addRow(wrapper: VueWrapper, key: string, value: string): Promise<void> {
  await button(wrapper, 'Add key').trigger('click')
  const rows = wrapper.findAll('[data-testid="data-row"]')
  const last = rows[rows.length - 1]
  await last.find('input[aria-label="Key"]').setValue(key)
  await last.find('textarea').setValue(value)
}

/** Picks a binary file in a file input and waits until it is read into a row. */
async function chooseBinaryFile(input: Element, file: File): Promise<void> {
  Object.defineProperty(input, 'files', { value: [file], configurable: true })
  input.dispatchEvent(new Event('change'))
  await vi.waitFor(() => {
    if (!document.body.querySelector('[data-testid="data-value-binary"]')) throw new Error('not read yet')
  })
}

async function chooseType(wrapper: VueWrapper, type: string): Promise<void> {
  await wrapper.find(`[data-testid="choice-Type"] [data-option="${type}"]`).trigger('click')
  await flushPromises()
}

async function name(wrapper: VueWrapper, value: string): Promise<void> {
  await wrapper.find('input[placeholder="my-app"]').setValue(value)
}

const sent = () => scout.applyManifest.mock.calls[0][0].manifest as string

function refusal(kind: string, field: string, message: string): ApplyManifestResponse {
  return {
    success: false, status: 'FAILED', message: '',
    results: [{
      documentIndex: 0, apiVersion: 'v1', kind, name: 'app', namespace: 'team-a', status: 'FAILED',
      reason: 'Invalid', fieldErrors: [{ field, message, type: 'FieldValueInvalid' }],
    }],
  }
}

const created = (kind: string): ApplyManifestResponse => ({
  success: true, status: 'SUCCESS', message: '',
  results: [{ documentIndex: 0, apiVersion: 'v1', kind, name: 'app', namespace: 'team-a', status: 'SUCCESS', action: 'CREATED' }],
})

beforeEach(() => {
  scout.applyManifest = vi.fn()
  confirm.mockClear()
  for (const spy of Object.values(notify)) spy.mockClear()
})

afterEach(() => {
  mounted.splice(0).forEach(wrapper => wrapper.unmount())
  document.body.innerHTML = ''
})

describe('the create view', () => {
  async function openLink(path: string): Promise<VueWrapper> {
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/c/:cluster/create/:resourceType', component: CreateView }, { path: '/:rest(.*)*', component: { render: () => null } }],
    })
    const wrapper = mount(defineComponent({ render: () => h(RouterView) }), { global: { plugins: [router] }, attachTo: document.body })
    mounted.push(wrapper)
    await router.push(path)
    await flushPromises()
    return wrapper
  }

  it('opens the kind’s page from a direct link', async () => {
    const secret = await openLink('/c/prod/create/secrets?ns=team-a')
    expect(secret.text()).toContain('Create Secret')
    expect(secret.find('[data-testid="choice-Type"]').exists()).toBe(true)
    const configMap = await openLink('/c/prod/create/configmaps?ns=team-a')
    expect(configMap.text()).toContain('Create ConfigMap')
    expect(configMap.find('[data-testid="data-size"]').exists()).toBe(true)
  })
})

describe('ConfigMapCreatePage', () => {
  it('writes typed keys into data and a binary file into binaryData, shortened in the preview', async () => {
    const { wrapper } = await open(ConfigMapCreatePage, 'ConfigMap')
    await name(wrapper, 'app')
    await addRow(wrapper, 'mode', 'fast')
    const fileInput = wrapper.find('input[aria-label="Add a key from a file"]').element
    await chooseBinaryFile(fileInput, new File([new Uint8Array([0xff, 0x00, 0x01])], 'blob.bin'))
    expect(wrapper.find('[data-testid="data-value-binary"]').text()).toContain('blob.bin')
    // 4 bytes of text and the file's base64 (4 characters) in the request.
    expect(wrapper.find('[data-testid="data-size"]').text()).toBe('8 B of 1.00 MiB')
    await button(wrapper, 'Preview').trigger('click')
    const preview = wrapper.find('[data-testid="create-preview"]').text()
    expect(preview).toContain('mode: fast')
    expect(preview).toContain('blob.bin: <binary, 3 B>')
    await button(wrapper, 'Back to form').trigger('click')

    scout.applyManifest.mockResolvedValue(created('ConfigMap'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(parseManifest(sent())).toMatchObject({ data: { mode: 'fast' }, binaryData: { 'blob.bin': '/wAB' } })
  })

  it('a bad key blocks Create and shows under its row', async () => {
    const { wrapper } = await open(ConfigMapCreatePage, 'ConfigMap')
    await name(wrapper, 'app')
    await addRow(wrapper, 'my file.txt', 'x')
    expect(wrapper.find('[data-testid="data-row-error"]').text()).toBe('Letters, digits, "-", "_" and "." only')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="data-error"]').text()).toBe('Some rows below need fixing')
  })

  it('puts a server error on a key on its row; an edit drops it', async () => {
    scout.applyManifest.mockResolvedValue(refusal('ConfigMap', 'data[mode]', 'Invalid value'))
    const { wrapper } = await open(ConfigMapCreatePage, 'ConfigMap')
    await name(wrapper, 'app')
    await addRow(wrapper, 'mode', 'fast')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="data-row-error"]').text()).toBe('Invalid value')
    expect(wrapper.find('[data-testid="create-errors"]').exists()).toBe(false)
    await wrapper.find('[data-testid="data-row"] textarea').setValue('slow')
    expect(wrapper.find('[data-testid="data-row-error"]').exists()).toBe(false)
  })

  // The values are ones Scout's decoder was checked to read back the same
  // (k8s.io/apimachinery YAMLOrJSONDecoder); those it refuses or changes are
  // refused here as text (dataRows.textProblem).
  it('sends values that read back the same', async () => {
    scout.applyManifest.mockResolvedValue(created('ConfigMap'))
    const values: Record<string, string> = {
      crlf: 'a\r\nb\r\n', trailing: 'x  \n  ', tabs: '\tindent\tme', later: 'x\n\tindented\n', nul: 'a\u0000b', bell: 'a\u0007b',
      yes: 'yes', octal: '0644', long: 'w '.repeat(400), colon: 'key: value', bom: '\uFEFFtext', lead: '  lead\nx', cr: 'a\rb',
    }
    const { wrapper } = await open(ConfigMapCreatePage, 'ConfigMap')
    await name(wrapper, 'app')
    for (const [key, value] of Object.entries(values)) await addRow(wrapper, key, value)
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect((parseManifest(sent()) as { data: Record<string, string> }).data).toEqual(values)
  })

  it('refuses typed text the hub cannot send as text, on its row', async () => {
    const { wrapper } = await open(ConfigMapCreatePage, 'ConfigMap')
    await name(wrapper, 'app')
    await addRow(wrapper, 'lines', 'a\u2028b')
    expect(wrapper.find('[data-testid="data-row-error"]').text()).toContain('From file')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
  })

  it('"From file" on a row keeps the file’s value and names the key', async () => {
    const { wrapper } = await open(ConfigMapCreatePage, 'ConfigMap')
    await name(wrapper, 'app')
    await button(wrapper, 'Add key').trigger('click')
    const input = wrapper.find('[data-testid="data-row"] input[type="file"]').element
    Object.defineProperty(input, 'files', { value: [new File(['hello'], 'greeting.txt')], configurable: true })
    input.dispatchEvent(new Event('change'))
    await vi.waitFor(() => {
      if ((wrapper.find('[data-testid="data-row"] input[aria-label="Key"]').element as HTMLInputElement).value !== 'greeting.txt') {
        throw new Error('not read yet')
      }
    })
    expect((wrapper.find('[data-testid="data-row"] textarea').element as HTMLTextAreaElement).value).toBe('hello')
    scout.applyManifest.mockResolvedValue(created('ConfigMap'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(parseManifest(sent())).toMatchObject({ data: { 'greeting.txt': 'hello' } })
  })
})

describe('the size limits', () => {
  it('values over 1 MiB are refused on the data, before any call', () => {
    const scope = effectScope()
    const form = scope.run(() => useConfigMapForm({
      clusterId: 'prod', namespace: 'team-a', target: { group: '', version: 'v1', kind: 'ConfigMap', namespaced: true, resource: 'configmaps' },
    }))!
    writeText(form.doc, ['metadata', 'name'], 'string', 'app')
    form.setRows([newRow('a', { text: 'x'.repeat(600 * 1024), binary: null }), newRow('b', { text: 'y'.repeat(600 * 1024), binary: null })])
    expect(form.validate()).toBe(false)
    expect(form.doc.errors.data).toBe('The values total 1.17 MiB: the limit is 1.00 MiB.')
    scope.stop()
  })

  it('a manifest over the hub’s limit is refused even when the values fit', () => {
    const scope = effectScope()
    const form = scope.run(() => useConfigMapForm({
      clusterId: 'prod', namespace: 'team-a', target: { group: '', version: 'v1', kind: 'ConfigMap', namespaced: true, resource: 'configmaps' },
    }))!
    writeText(form.doc, ['metadata', 'name'], 'string', 'app')
    // 900 KiB of binary is 1.2 MiB of base64 text.
    const base64 = 'A'.repeat(Math.ceil((900 * 1024) / 3) * 4)
    form.setRows([newRow('blob', { text: '', binary: { base64, bytes: 900 * 1024, name: 'blob' } })])
    expect(form.validate()).toBe(false)
    expect(form.doc.errors).toEqual({})
    expect(form.generalErrors.value[0]).toContain('too large to send')
    scope.stop()
  })
})

describe('SecretCreatePage', () => {
  it('masks values in the preview, sends them as typed, and keeps them out of notifications', async () => {
    const { wrapper } = await open(SecretCreatePage, 'Secret')
    await name(wrapper, 'app')
    await addRow(wrapper, 'password', 'hunter2')
    await button(wrapper, 'Preview').trigger('click')
    const preview = wrapper.find('[data-testid="create-preview"]').text()
    expect(preview).toContain('password: ••••')
    expect(preview).not.toContain('hunter2')
    await button(wrapper, 'Back to form').trigger('click')

    scout.applyManifest.mockResolvedValue(created('Secret'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(parseManifest(sent())).toMatchObject({ type: 'Opaque', stringData: { password: 'hunter2' } })
    expect(JSON.stringify([...notify.success.mock.calls, ...notify.error.mock.calls])).not.toContain('hunter2')
  })

  it('asks before a type switch drops what was entered', async () => {
    const { wrapper } = await open(SecretCreatePage, 'Secret')
    await addRow(wrapper, 'token', 'abc')
    await chooseType(wrapper, 'kubernetes.io/tls')
    expect(confirm).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="secret-tls"]').exists()).toBe(false)
    confirm.mockResolvedValueOnce('confirm')
    await chooseType(wrapper, 'kubernetes.io/tls')
    expect(wrapper.find('[data-testid="secret-tls"]').exists()).toBe(true)
    expect(wrapper.findAll('[data-testid="data-row"]')).toHaveLength(0)
  })

  it('basic-auth: neither field blocks Create; one is enough and both keys go', async () => {
    const { wrapper } = await open(SecretCreatePage, 'Secret')
    await name(wrapper, 'app')
    await chooseType(wrapper, 'kubernetes.io/basic-auth')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="secret-basic-auth"]').text()).toContain('Enter a username, a password or both')
    await wrapper.find('#basic-password').setValue('s3cret')
    scout.applyManifest.mockResolvedValue(created('Secret'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(parseManifest(sent())).toMatchObject({ type: 'kubernetes.io/basic-auth', stringData: { username: '', password: 's3cret' } })
  })

  it('registry login: required fields first, then one .dockerconfigjson', async () => {
    const { wrapper } = await open(SecretCreatePage, 'Secret')
    await name(wrapper, 'app')
    await chooseType(wrapper, 'kubernetes.io/dockerconfigjson')
    expect((wrapper.find('#login-server').element as HTMLInputElement).value).toBe('https://index.docker.io/v1/')
    expect(wrapper.find('#login-password').attributes('autocomplete')).toBe('new-password')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(scout.applyManifest).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="secret-login"]').text()).toContain('Required')
    await wrapper.find('#login-username').setValue('jo')
    await wrapper.find('#login-password').setValue('tok')
    scout.applyManifest.mockResolvedValue(created('Secret'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    const object = parseManifest(sent()) as { type: string; stringData: Record<string, string> }
    expect(object.type).toBe('kubernetes.io/dockerconfigjson')
    expect(JSON.parse(object.stringData['.dockerconfigjson']).auths['https://index.docker.io/v1/']).toMatchObject({ username: 'jo', auth: 'am86dG9r' })
  })

  it('"Other type" takes the typed name on blur and keeps Opaque’s rows', async () => {
    const { wrapper } = await open(SecretCreatePage, 'Secret')
    await name(wrapper, 'app')
    await addRow(wrapper, 'token', 'abc')
    await chooseType(wrapper, 'other')
    const typeName = wrapper.find('#secret-type-name')
    await typeName.setValue('example.com/custom')
    await typeName.trigger('blur')
    await flushPromises()
    expect(confirm).not.toHaveBeenCalled()
    scout.applyManifest.mockResolvedValue(created('Secret'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(parseManifest(sent())).toMatchObject({ type: 'example.com/custom', stringData: { token: 'abc' } })
  })

  it('shows a server error on the type under the type menu', async () => {
    scout.applyManifest.mockResolvedValue(refusal('Secret', 'type', 'Forbidden by policy'))
    const { wrapper } = await open(SecretCreatePage, 'Secret')
    await name(wrapper, 'app')
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="secret-type-error"]').text()).toBe('Forbidden by policy')
  })

  it('puts a server error on data[tls.key] on the key’s field', async () => {
    const { wrapper } = await open(SecretCreatePage, 'Secret')
    await name(wrapper, 'app')
    await chooseType(wrapper, 'kubernetes.io/tls')
    const [crt, key] = wrapper.findAll('[data-testid="secret-tls"] textarea')
    await crt.setValue('-----BEGIN CERTIFICATE-----')
    await key.setValue('-----BEGIN PRIVATE KEY-----')
    scout.applyManifest.mockResolvedValue(refusal('Secret', 'data[tls.key]', 'Required value'))
    await button(wrapper, 'Create').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="secret-tls"]').text()).toContain('Required value')
    expect(wrapper.find('[data-testid="create-errors"]').exists()).toBe(false)
  })
})
