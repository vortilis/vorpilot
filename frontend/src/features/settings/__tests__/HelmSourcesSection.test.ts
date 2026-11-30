/**
 * HelmSourcesSection.test.ts — Desktop's chart sources settings: Helm's
 * repositories listed read-only, an own source added with its password sent
 * once, edited keeping the stored password, removed on a second click; a
 * shadowed source and entries the file left out are shown as such.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import HelmSourcesSection from '../HelmSourcesSection.vue'

const ListHelmSources = vi.fn()
const GetHelmAppSources = vi.fn()
const SaveHelmAppSource = vi.fn()
const TestHelmAppSource = vi.fn()
const RemoveHelmAppSource = vi.fn()
vi.mock('../../../../wailsjs/go/backend/ScoutBackend', () => ({
  ListHelmSources: () => ListHelmSources(),
  GetHelmAppSources: () => GetHelmAppSources(),
  SaveHelmAppSource: (input: unknown) => SaveHelmAppSource(input),
  TestHelmAppSource: (input: unknown) => TestHelmAppSource(input),
  RemoveHelmAppSource: (name: string) => RemoveHelmAppSource(name),
}))

function el(id: string): HTMLElement {
  return document.querySelector(`[data-testid="${id}"]`) as HTMLElement
}

async function type(id: string, value: string) {
  const input = el(id) as HTMLInputElement
  input.value = value
  input.dispatchEvent(new Event('input'))
  await flushPromises()
}

describe('HelmSourcesSection', () => {
  beforeEach(() => {
    document.body.innerHTML = ''
    ListHelmSources.mockReset().mockResolvedValue({
      outboundEnabled: true,
      sources: [
        { name: 'jetstack', kind: 'http', url: 'https://charts.jetstack.io', origin: 'helm' },
        { name: 'registry', kind: 'oci', url: 'oci://registry.example.com/charts', origin: 'app' },
      ],
    })
    GetHelmAppSources.mockReset().mockResolvedValue({
      sources: [{ name: 'registry', kind: 'oci', url: 'oci://registry.example.com/charts', username: 'robot', hasPassword: true, shadowed: false }],
      problem: '',
    })
    SaveHelmAppSource.mockReset().mockResolvedValue({ error: '', charts: 3 })
    TestHelmAppSource.mockReset().mockResolvedValue({ error: '', charts: 3 })
    RemoveHelmAppSource.mockReset().mockResolvedValue(undefined)
  })

  it('lists Helm repositories apart from its own, and adds one with a password', async () => {
    const wrapper = mount(HelmSourcesSection, { attachTo: document.body })
    await flushPromises()
    expect(document.body.textContent).toContain('https://charts.jetstack.io')
    expect(el('helm-own-sources').textContent).toContain('registry')
    expect(el('helm-own-sources').textContent).not.toContain('jetstack')

    el('helm-source-add').click()
    await flushPromises()
    await type('helm-source-name', 'private')
    await type('helm-source-url', 'https://charts.example.com')
    await type('helm-source-password', 't0ken')
    el('helm-source-save').click()
    await flushPromises()
    expect(SaveHelmAppSource).toHaveBeenCalledWith(expect.objectContaining({
      previousName: '', name: 'private', kind: 'http', url: 'https://charts.example.com', password: 't0ken', setPassword: true, skipCheck: false,
    }))
    expect(el('helm-source-form')).toBeNull()
    wrapper.unmount()
  })

  it('tries the source: Test says what it found, a failed save offers "Save anyway"', async () => {
    const wrapper = mount(HelmSourcesSection, { attachTo: document.body })
    await flushPromises()
    el('helm-source-add').click()
    await flushPromises()
    await type('helm-source-name', 'private')
    await type('helm-source-url', 'https://charts.example.com')
    el('helm-source-test').click()
    await flushPromises()
    expect(el('helm-source-check').textContent).toContain('its index lists 3 charts')
    expect(el('helm-source-save-anyway')).toBeNull()

    SaveHelmAppSource.mockResolvedValueOnce({ error: 'refused the credentials (401)', charts: 0 })
    el('helm-source-save').click()
    await flushPromises()
    expect(el('helm-source-check').textContent).toContain('refused the credentials (401)')
    expect(el('helm-source-form')).not.toBeNull()
    el('helm-source-save-anyway').click()
    await flushPromises()
    expect(SaveHelmAppSource).toHaveBeenLastCalledWith(expect.objectContaining({ name: 'private', skipCheck: true }))
    expect(el('helm-source-form')).toBeNull()
    wrapper.unmount()
  })

  it('drops a check that answers after the form changed, and hides an old one on an edit', async () => {
    let answer: (v: unknown) => void = () => {}
    TestHelmAppSource.mockReturnValueOnce(new Promise(resolve => { answer = resolve }))
    const wrapper = mount(HelmSourcesSection, { attachTo: document.body })
    await flushPromises()
    el('helm-source-add').click()
    await flushPromises()
    await type('helm-source-name', 'slow')
    await type('helm-source-url', 'https://slow.example.com')
    el('helm-source-test').click()
    await type('helm-source-url', 'https://fixed.example.com') // edited while the test runs
    answer({ error: 'did not answer in time', charts: 0 })
    await flushPromises()
    expect(el('helm-source-check')).toBeNull()
    expect(el('helm-source-save-anyway')).toBeNull()

    el('helm-source-test').click()
    await flushPromises()
    expect(el('helm-source-check')).not.toBeNull()
    await type('helm-source-name', 'renamed')
    expect(el('helm-source-check')).toBeNull()
    wrapper.unmount()
  })

  it('edits keeping the stored password, and removes on a second click', async () => {
    const wrapper = mount(HelmSourcesSection, { attachTo: document.body })
    await flushPromises()
    ;(document.querySelector('[title="Edit"]') as HTMLButtonElement).click()
    await flushPromises()
    await type('helm-source-url', 'oci://registry.example.com/other')
    el('helm-source-save').click()
    await flushPromises()
    expect(SaveHelmAppSource).toHaveBeenCalledWith(expect.objectContaining({
      previousName: 'registry', name: 'registry', url: 'oci://registry.example.com/other', password: '', setPassword: false,
    }))

    el('helm-source-remove-registry').click()
    await flushPromises()
    expect(RemoveHelmAppSource).not.toHaveBeenCalled()
    el('helm-source-remove-registry').click()
    await flushPromises()
    expect(RemoveHelmAppSource).toHaveBeenCalledWith('registry')
    wrapper.unmount()
  })

  it('marks a source a Helm repository shadows, and names entries the file left out', async () => {
    GetHelmAppSources.mockResolvedValueOnce({
      sources: [{ name: 'jetstack', kind: 'http', url: 'https://mirror.example.com', username: '', hasPassword: false, shadowed: true }],
      problem: 'helm-sources.json: entries left out (source "bad": kind must be http or oci)',
    })
    const wrapper = mount(HelmSourcesSection, { attachTo: document.body })
    await flushPromises()
    expect(el('helm-source-shadowed-jetstack').textContent).toContain('Not used')
    expect(el('helm-own-sources-problem').textContent).toContain('source "bad"')
    wrapper.unmount()
  })

  it('shows the error a save ends with', async () => {
    SaveHelmAppSource.mockRejectedValueOnce(new Error('the password could not be kept in the system keychain: no keychain'))
    const wrapper = mount(HelmSourcesSection, { attachTo: document.body })
    await flushPromises()
    el('helm-source-add').click()
    await flushPromises()
    await type('helm-source-name', 'x')
    await type('helm-source-url', 'https://x.example.com')
    el('helm-source-save').click()
    await flushPromises()
    expect(el('helm-source-error').textContent).toContain('system keychain')
    wrapper.unmount()
  })
})
