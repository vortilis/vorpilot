/**
 * HelmChartVersions.test.ts — the release page's chart versions: the chart's
 * project goes with the question, a source holding another project's chart of
 * that name is listed as such with no version to upgrade to, the others offer
 * their versions, and nothing is asked without sources.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import HelmChartVersions from '../HelmChartVersions.vue'

const listHelmSources = vi.fn()
const getHelmChartVersions = vi.fn()
vi.mock('@/services/scoutClient', () => ({
  useScoutClient: () => ({ listHelmSources, getHelmChartVersions }),
}))

const versions = [
  { version: '1.2.0', appVersion: '', changelog: '', newer: true },
  { version: '1.0.0', appVersion: '', changelog: '', newer: false },
]

describe('HelmChartVersions', () => {
  beforeEach(() => {
    listHelmSources.mockReset().mockResolvedValue({ outboundEnabled: true, sources: [{ name: 'a', kind: 'http', url: 'https://a', origin: 'server' }] })
    getHelmChartVersions.mockReset().mockResolvedValue([
      { source: 'theirs', error: '', foreign: true, versions },
      { source: 'mine', error: '', foreign: false, versions },
    ])
  })

  it('lists a foreign source without upgrades and offers the others', async () => {
    const project = { home: 'https://web.example.org', sources: [] }
    const wrapper = mount(HelmChartVersions, { props: { chart: 'web', version: '1.0.0', project, canUpgrade: true } })
    await flushPromises()
    expect(getHelmChartVersions).toHaveBeenCalledWith('web', '1.0.0', project, expect.any(AbortSignal))
    expect(wrapper.find('[data-testid="helm-versions-foreign"]').text()).toContain("another project's chart named web")
    const upgrades = wrapper.findAll('[data-testid="helm-version-upgrade"]')
    expect(upgrades).toHaveLength(1)
    await upgrades[0]!.trigger('click')
    expect(wrapper.emitted('upgrade')?.[0]).toEqual(['mine', '1.2.0'])
  })

  it('names the sources not read on one line at the end', async () => {
    getHelmChartVersions.mockResolvedValue([
      { source: 'bitnami', error: 'asks for credentials (401)', foreign: false, versions: [] },
      { source: 'mine', error: '', foreign: false, versions },
    ])
    const wrapper = mount(HelmChartVersions, { props: { chart: 'web', version: '1.0.0', canUpgrade: true } })
    await flushPromises()
    expect(wrapper.find('[data-testid="helm-versions-unread"]').text()).toBe('Not read: bitnami (asks for credentials (401))')
    expect(wrapper.text()).not.toContain('No configured source holds')
    expect(wrapper.findAll('[data-testid="helm-version-upgrade"]')).toHaveLength(1)
  })

  it('asks nothing without sources', async () => {
    listHelmSources.mockResolvedValue({ outboundEnabled: false, sources: [] })
    const wrapper = mount(HelmChartVersions, { props: { chart: 'web', version: '1.0.0' } })
    await flushPromises()
    expect(getHelmChartVersions).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('No chart sources are configured.')
  })
})
