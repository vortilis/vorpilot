/**
 * ResourceTableFooter.test.ts — Unit tests for ResourceTableFooter component.
 *
 * Tests cover:
 * - selectedCount prop: hidden when 0, visible when > 0
 * - Item count text rendering
 * - Context chips rendering (cluster/namespace/resource)
 * - Connection status icon (Cable vs Unplug)
 * - Refresh button emits event
 * - Last update time display
 */

import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import ResourceTableFooter from '../ResourceTableFooter.vue'

/** Default required props for mounting the component */
function defaultProps(overrides: Record<string, unknown> = {}) {
  return {
    itemCountText: '10 items',
    isStreaming: true,
    connectionHealth: 'live' as const,
    connectionTooltip: 'Connected',
    formattedLastUpdate: '5s ago',
    loading: false,
    ...overrides,
  }
}

describe('ResourceTableFooter — selectedCount', () => {
  test('does not show "selected" text when selectedCount is 0 (default)', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps(),
    })

    expect(wrapper.text()).not.toContain('selected')
  })

  test('does not show "selected" text when selectedCount is explicitly 0', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ selectedCount: 0 }),
    })

    expect(wrapper.text()).not.toContain('selected')
  })

  test('shows "5 selected" when selectedCount is 5', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ selectedCount: 5 }),
    })

    expect(wrapper.text()).toContain('5 selected')
  })

  test('shows "1 selected" when selectedCount is 1', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ selectedCount: 1 }),
    })

    expect(wrapper.text()).toContain('1 selected')
  })

  test('shows separator pipe with selected count', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ selectedCount: 3 }),
    })

    expect(wrapper.text()).toContain('|')
    expect(wrapper.text()).toContain('3 selected')
  })

  test('updates when selectedCount changes from 0 to positive', async () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ selectedCount: 0 }),
    })

    expect(wrapper.text()).not.toContain('selected')

    await wrapper.setProps({ selectedCount: 7 })

    expect(wrapper.text()).toContain('7 selected')
  })

  test('hides when selectedCount changes from positive to 0', async () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ selectedCount: 3 }),
    })

    expect(wrapper.text()).toContain('3 selected')

    await wrapper.setProps({ selectedCount: 0 })

    expect(wrapper.text()).not.toContain('selected')
  })
})

describe('ResourceTableFooter — item count', () => {
  test('renders itemCountText', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ itemCountText: '42 of 100' }),
    })

    expect(wrapper.text()).toContain('42 of 100')
  })
})

describe('ResourceTableFooter — context chips', () => {
  test('renders context chips when provided', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({
        footerCluster: 'k3d-test',
        footerNamespace: 'default',
        footerResource: 'pods',
      }),
    })

    expect(wrapper.text()).toContain('k3d-test')
    expect(wrapper.text()).toContain('default')
    expect(wrapper.text()).toContain('pods')
    expect(wrapper.findAll('.context-chip')).toHaveLength(3)
  })

  test('does not render center section when no context props', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps(),
    })

    expect(wrapper.find('.footer-center').exists()).toBe(false)
  })

  test('renders partial chips (only cluster and resource)', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({
        footerCluster: 'k3d-test',
        footerResource: 'nodes',
      }),
    })

    expect(wrapper.findAll('.context-chip')).toHaveLength(2)
    expect(wrapper.text()).toContain('k3d-test')
    expect(wrapper.text()).toContain('nodes')
    expect(wrapper.text()).not.toContain('namespace')
  })

  // An "All namespaces" table served from the readable namespaces
  test('the namespace chip can show the readable namespaces with its own label and tooltip', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({
        footerNamespace: '2 accessible',
        footerNamespaceLabel: 'namespaces',
        footerNamespaceTitle: 'team-a, team-b',
      }),
    })

    const chip = wrapper.find('[data-testid="footer-namespace-chip"]')
    expect(chip.text()).toContain('namespaces')
    expect(chip.text()).toContain('2 accessible')
    expect(chip.attributes('title')).toBe('team-a, team-b')
  })

  test('a plain namespace keeps the "namespace" label and no tooltip', () => {
    const wrapper = mount(ResourceTableFooter, { props: defaultProps({ footerNamespace: 'default' }) })
    const chip = wrapper.find('[data-testid="footer-namespace-chip"]')
    expect(chip.find('.context-chip__label').text()).toBe('namespace')
    expect(chip.attributes('title')).toBeUndefined()
  })

  // The hint comes with the limit, which the view passes for a cut
  // list only; the admin flag picks the text.
  test('a list cut at the hub limit points an admin to the setting', async () => {
    const plain = mount(ResourceTableFooter, {
      props: defaultProps({ footerNamespace: '2 accessible', footerNamespaceLabel: 'namespaces' }),
      global: { stubs: { RouterLink: true } },
    })
    expect(plain.find('[data-testid="scope-limit-hint"]').exists()).toBe(false)
    expect(plain.find('[data-testid="footer-namespace-chip"]').classes()).not.toContain('context-chip--warning')

    const admin = mount(ResourceTableFooter, {
      props: defaultProps({
        footerNamespace: 'first 50 accessible', footerNamespaceLabel: 'namespaces',
        footerNamespaceLimit: { limit: 50, admin: true },
      }),
      global: { stubs: { RouterLink: { template: '<a data-testid="scope-limit-hint-link"><slot /></a>' } } },
      attachTo: document.body,
    })
    expect(admin.find('[data-testid="footer-namespace-chip"]').classes()).toContain('context-chip--warning')
    const hint = admin.find('[data-testid="scope-limit-hint"]')
    expect(hint.attributes('aria-label')).toBe('Limited by SCOUT_ACCESS_SCOPE_MAX_NAMESPACES')
    await hint.trigger('click')
    expect(document.body.textContent).toContain('SCOUT_ACCESS_SCOPE_MAX_NAMESPACES (50)')
    // The link to the settings comes from an extension (scopeLimitHint.test.ts); none here.
    expect(document.body.querySelector('[data-testid="scope-limit-hint-link"]')).toBeNull()
    admin.unmount()
  })

  test('a list cut at the hub limit tells a user what to do, without the variable', async () => {
    const user = mount(ResourceTableFooter, {
      props: defaultProps({
        footerNamespace: 'first 50 accessible', footerNamespaceLabel: 'namespaces',
        footerNamespaceLimit: { limit: 50, admin: false },
      }),
      global: { stubs: { RouterLink: true } },
      attachTo: document.body,
    })
    const hint = user.find('[data-testid="scope-limit-hint"]')
    expect(hint.attributes('aria-label')).toBe('Why the list is limited')
    await hint.trigger('click')
    const text = document.body.textContent ?? ''
    expect(text).toContain('the first 50 of the namespaces you can read')
    expect(text).toContain('ask your VorPilot admin to raise the limit')
    expect(text).not.toContain('SCOUT_ACCESS_SCOPE_MAX_NAMESPACES')
    user.unmount()
  })
})

describe('ResourceTableFooter — connection status icon', () => {
  test('renders Cable icon for live connection', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ connectionHealth: 'live', isStreaming: true }),
    })

    const icon = wrapper.find('.status-icon')
    expect(icon.exists()).toBe(true)
    expect(icon.classes()).toContain('status-icon--active')
  })

  test('renders reconnecting state', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ connectionHealth: 'reconnecting' }),
    })

    const icon = wrapper.find('.status-icon')
    expect(icon.classes()).toContain('status-icon--reconnecting')
  })

  test('renders error state with Unplug icon', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ connectionHealth: 'error' }),
    })

    const icon = wrapper.find('.status-icon')
    expect(icon.classes()).toContain('status-icon--error')
  })

  test('renders stale state', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ connectionHealth: 'stale' }),
    })

    const icon = wrapper.find('.status-icon')
    expect(icon.classes()).toContain('status-icon--stale')
  })
})

describe('ResourceTableFooter — refresh button', () => {
  test('emits refresh on click', async () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps(),
    })

    await wrapper.find('.refresh-btn').trigger('click')

    expect(wrapper.emitted('refresh')).toHaveLength(1)
  })

  test('refresh button is disabled when loading', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ loading: true }),
    })

    const btn = wrapper.find('.refresh-btn')
    expect((btn.element as HTMLButtonElement).disabled).toBe(true)
  })
})

describe('ResourceTableFooter — last update time', () => {
  test('shows formattedLastUpdate when provided', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ formattedLastUpdate: '10s ago' }),
    })

    expect(wrapper.text()).toContain('10s ago')
  })

  test('does not show time when formattedLastUpdate is null', () => {
    const wrapper = mount(ResourceTableFooter, {
      props: defaultProps({ formattedLastUpdate: null }),
    })

    expect(wrapper.find('.status-time').exists()).toBe(false)
  })
})
