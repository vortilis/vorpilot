/**
 * UpgradeFindingCard.test.ts — an object's link: a Kubernetes resource opens
 * its page by kind key, a Helm release the release's page in this cluster,
 * an unserved kind is no link.
 */
import { beforeEach, describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { finding } from './upgradeFixtures'

const push = vi.fn()
vi.mock('vue-router', () => ({ useRoute: () => ({ params: { cluster: 'prod' } }), useRouter: () => ({ push }) }))
const navigateToByKindKey = vi.fn()
vi.mock('@/composables/useResourceNavigation', () => ({ useResourceNavigation: () => ({ navigateToByKindKey }) }))

import UpgradeFindingCard from '../UpgradeFindingCard.vue'

function card(open = true) {
  return mount(UpgradeFindingCard, {
    props: {
      open,
      finding: finding('', 'blocker', {
        check: 'helm-apis',
        objects: [
          { kind: 'Helm release', resourceType: 'helm-release', namespace: 'apps', name: 'web' },
          { kind: 'Ingress', resourceType: '', namespace: 'apps', name: 'old' },
          { kind: 'Pod', resourceType: 'pods', namespace: 'apps', name: 'web-0' },
        ],
      }),
    },
  })
}

describe('UpgradeFindingCard links', () => {
  beforeEach(() => {
    push.mockClear()
    navigateToByKindKey.mockClear()
  })

  it('counts the objects, not the release named first', () => {
    expect(card(false).text()).toContain('2 objects')
  })

  it('opens a Helm release on its page', async () => {
    const buttons = card().find('[data-testid="upgrade-finding-objects"]').findAll('button')
    await buttons[0].trigger('click')
    expect(push).toHaveBeenCalledWith({ name: 'helm-release', params: { cluster: 'prod', namespace: 'apps', release: 'web' } })
    expect(navigateToByKindKey).not.toHaveBeenCalled()
  })

  it('opens a resource by its kind key, and an unserved kind is no link', async () => {
    const objects = card().find('[data-testid="upgrade-finding-objects"]')
    const buttons = objects.findAll('button')
    expect(buttons).toHaveLength(2)
    expect(objects.text()).toContain('apps/old')
    await buttons[1].trigger('click')
    expect(navigateToByKindKey).toHaveBeenCalledWith('pods', 'web-0', { namespace: 'apps' })
    expect(push).not.toHaveBeenCalled()
  })
})
