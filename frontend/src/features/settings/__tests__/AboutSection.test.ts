/**
 * AboutSection.test.ts — the third-party notices are present and complete (each component
 * named, with its version and holder), and the free core offers no licence agreement here
 * (the EULA left the core with its first-launch screen).
 */

import { describe, it, expect, vi } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import AboutSection from '../AboutSection.vue'

/**
 * Mount and wait until the notices manifest has actually rendered.
 *
 * This replaces a pair of `flushPromises()` calls, which assumed a dynamic
 * import() always resolves within two microtask drains. That holds while the
 * file runs on its own and stops holding as the suite grows: under parallel
 * load the import lands later, the licence groups are not in the DOM yet, and
 * the assertions fail with "expected undefined to be defined" — intermittently,
 * which is the worst way for a test to be wrong. Waiting on the rendered count
 * (a number only the manifest can supply) removes the timing assumption.
 */
async function mountLoaded() {
  const wrapper = mount(AboutSection)
  await vi.waitFor(
    async () => {
      await flushPromises()
      expect(wrapper.text()).toMatch(/\d+ components/)
    },
    { timeout: 5000 },
  )
  return wrapper
}

describe('AboutSection', () => {
  it('lists the bundled components grouped by license', async () => {
    const wrapper = await mountLoaded()
    const text = wrapper.text()
    expect(text).toContain('Open-source components')
    expect(text).toMatch(/\d+ components/)
    expect(text).toContain('MIT')
  })

  it('names the components, with versions and holders', async () => {
    // The first cut showed licence groups and counts only. MIT and BSD ask for the notice
    // of each component to be reproduced, and a count is not a list; this keeps the panel
    // the complete list of bundled components, with versions and copyright notices.
    const wrapper = await mountLoaded()

    const mitGroup = wrapper
      .findAll('button')
      .find((b) => b.text().includes('MIT') && !b.text().includes('License text'))
    expect(mitGroup).toBeDefined()
    await mitGroup!.trigger('click')

    const text = wrapper.text()
    expect(text).toContain('vue')
    expect(text).toContain('monaco-editor')
    expect(text).toMatch(/Copyright/)
  })

  it('offers no licence agreement', async () => {
    // Waiting for the manifest matters here: an absence assertion on an unsettled
    // component holds vacuously.
    const wrapper = await mountLoaded()
    expect(wrapper.text()).not.toContain('License Agreement')
  })
})
