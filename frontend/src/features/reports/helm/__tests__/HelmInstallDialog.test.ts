/**
 * HelmInstallDialog.test.ts — installing a chart: the search picks a chart,
 * the form starts with its name as the release and empty values (only the
 * overrides are sent), the preview lists what it creates and its notes, the
 * install sends the source, chart, version, digest and create-namespace, the
 * helm command follows the choices, a chart from Artifact Hub goes by its
 * catalog repository (its versions from its details, a warning, an oci
 * command), and a blocked preview stops the install.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import HelmInstallDialog from '../HelmInstallDialog.vue'

const searchHelmCharts = vi.fn()
const getHelmChartVersions = vi.fn()
const getHelmChart = vi.fn()
const previewHelmInstall = vi.fn()
const runHelmOperation = vi.fn()
const listHelmSources = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ searchHelmCharts, getHelmChartVersions, getHelmChart, previewHelmInstall, runHelmOperation, listHelmSources, planHelmOperation: vi.fn() }),
}))
vi.mock('vue-router', () => ({ useRouter: () => ({ push: vi.fn() }) }))
vi.mock('@/composables/keyboard/useDialogKeyboard', () => ({ useDialogKeyboard: () => ({ dialogRef: ref(null) }) }))
vi.mock('@/components/CodeEditor.vue', () => ({
  default: defineComponent({
    props: ['modelValue', 'readOnly'], emits: ['update:modelValue'],
    template: '<textarea data-testid="editor" :value="modelValue" :readonly="readOnly" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  }),
}))

function el(id: string): HTMLElement {
  return document.querySelector(`[data-testid="${id}"]`) as HTMLElement
}

const preview = {
  blockedReason: '', manifest: 'apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: web\n---\napiVersion: v1\nkind: Service\nmetadata:\n  name: web\n',
  hooks: [], denied: [], permissionsUnknown: false, applyErrors: [], notes: ['Namespace shop is created first; the objects inside it are checked by permission only, as they cannot be tried before it exists.'],
  chartDigest: 'sha256:abc', namespaceMissing: true, timeoutSeconds: 300,
}

async function open() {
  const wrapper = mount(HelmInstallDialog, { props: { open: true, cluster: 'c1', namespace: 'apps' }, attachTo: document.body })
  await new Promise(resolve => setTimeout(resolve, 350)) // the search pause
  await flushPromises()
  return wrapper
}

describe('HelmInstallDialog', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    document.body.innerHTML = ''
    listHelmSources.mockReset().mockResolvedValue({ outboundEnabled: true, sources: [{ name: 'repo', kind: 'http', url: 'https://charts.example.com', origin: 'server' }] })
    searchHelmCharts.mockReset().mockResolvedValue({
      results: [{ source: 'repo', name: 'web', version: '1.3.0', appVersion: '3', description: 'A web app', deprecated: false }], errors: [], truncated: false,
    })
    getHelmChartVersions.mockReset().mockResolvedValue([{ source: 'repo', error: '', foreign: false, versions: [{ version: '1.3.0', appVersion: '3', changelog: '', newer: false }] }])
    getHelmChart.mockReset().mockResolvedValue({
      name: 'web', version: '1.3.0', appVersion: '3', description: 'A web app', readme: '# web', valuesYaml: 'size: small\n',
      valuesSchemaJson: '', kubeVersion: '>=1.29.0-0', deprecated: false, crds: [], digest: 'sha256:abc', home: '', sources: [],
    })
    previewHelmInstall.mockReset().mockResolvedValue(preview)
    runHelmOperation.mockReset().mockResolvedValue({ success: true, error: '', kept: [] })
  })

  it('finds, configures, previews and installs with the overrides only', async () => {
    const wrapper = await open()
    el('helm-chart-result-repo-web').click()
    await flushPromises()
    expect((el('helm-install-name') as HTMLInputElement).value).toBe('web')
    expect((el('editor') as HTMLTextAreaElement).value).toBe('') // the defaults are not the user's values
    expect(el('helm-install-details').textContent).toContain('Needs Kubernetes >=1.29.0-0')
    const ns = el('helm-install-namespace') as HTMLInputElement
    ns.value = 'shop'
    ns.dispatchEvent(new Event('input'))
    el('helm-install-create-namespace').click()
    await flushPromises()
    expect(document.body.textContent).toContain('helm repo add repo https://charts.example.com')
    expect(document.body.textContent).toContain('helm install web repo/web --version 1.3.0 -n shop --create-namespace --wait')

    el('helm-install-preview').click()
    await flushPromises()
    expect(previewHelmInstall).toHaveBeenCalledWith('c1', 'shop', 'web', { source: 'repo', artifactHubRepository: '' }, 'web', '1.3.0', '', true)
    expect(el('helm-install-objects').textContent).toContain('ConfigMap web')
    expect(el('helm-install-objects').textContent).toContain('Service web')
    expect(el('helm-install-notes').textContent).toContain('Namespace shop is created first')

    el('helm-install-apply').click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({
      kind: 'install', clusterId: 'c1', namespace: 'shop', name: 'web', valuesYaml: '',
      source: 'repo', chart: 'web', chartVersion: '1.3.0', chartDigest: 'sha256:abc', createNamespace: true,
    })
    expect(el('helm-install-open')).not.toBeNull()
    wrapper.unmount()
  })

  it('installs a chart Artifact Hub lists from the repository it names, with its versions and a warning', async () => {
    listHelmSources.mockResolvedValue({ outboundEnabled: true, artifactHub: true, sources: [] })
    searchHelmCharts.mockResolvedValue({
      results: [{
        source: '', name: 'nginx', version: '18.1.0', appVersion: '1.27', description: 'NGINX', deprecated: false,
        artifactHubRepository: 'bitnami', repositoryUrl: 'https://charts.bitnami.com/bitnami', signed: true, official: false, verifiedPublisher: true,
      }],
      errors: [], truncated: false,
    })
    getHelmChart.mockResolvedValue({
      name: 'nginx', version: '18.1.0', appVersion: '1.27', description: 'NGINX', readme: '', valuesYaml: '', valuesSchemaJson: '',
      kubeVersion: '', deprecated: false, crds: [], digest: 'sha256:abc', home: '', sources: [], versions: ['18.1.0', '18.0.0'],
      repositoryUrl: 'https://charts.bitnami.com/bitnami', contentUrl: 'oci://registry-1.docker.io/bitnamicharts/nginx:18.1.0',
      signed: true, official: false, verifiedPublisher: true,
    })
    const wrapper = await open()
    const group = el('helm-chart-group-artifacthub')
    expect(group.textContent).toContain('Artifact Hub')
    expect(group.textContent).toContain('bitnami')
    expect(group.textContent).toContain('verified publisher')
    // A folded group hides its charts, and unfolds again.
    ;(group.querySelector('button[aria-expanded]') as HTMLElement).click()
    await flushPromises()
    expect(el('helm-chart-result-artifacthub-bitnami-nginx')).toBeNull()
    ;(group.querySelector('button[aria-expanded]') as HTMLElement).click()
    await flushPromises()
    el('helm-chart-result-artifacthub-bitnami-nginx').click()
    await flushPromises()
    expect(getHelmChartVersions).not.toHaveBeenCalled()
    expect(getHelmChart).toHaveBeenCalledWith({ source: '', artifactHubRepository: 'bitnami' }, 'nginx', '18.1.0')
    expect(el('helm-install-artifact-hub').textContent).toContain('Anyone can publish on Artifact Hub')
    expect(document.body.textContent).toContain('helm install nginx oci://registry-1.docker.io/bitnamicharts/nginx --version 18.1.0')
    expect(document.body.textContent).not.toContain('helm repo add')

    el('helm-install-preview').click()
    await flushPromises()
    expect(previewHelmInstall.mock.calls[0][3]).toEqual({ source: '', artifactHubRepository: 'bitnami' })
    el('helm-install-apply').click()
    await flushPromises()
    expect(runHelmOperation.mock.calls[0][0]).toMatchObject({ kind: 'install', source: '', artifactHubRepository: 'bitnami', chart: 'nginx' })
    wrapper.unmount()
  })

  it('stops at a blocked preview', async () => {
    previewHelmInstall.mockResolvedValueOnce({ ...preview, blockedReason: 'a release named web already exists in apps (deployed)' })
    const wrapper = await open()
    el('helm-chart-result-repo-web').click()
    await flushPromises()
    el('helm-install-preview').click()
    await flushPromises()
    expect(el('helm-install-blocked').textContent).toContain('already exists')
    expect((el('helm-install-apply') as HTMLButtonElement).disabled).toBe(true)
    wrapper.unmount()
  })
})
