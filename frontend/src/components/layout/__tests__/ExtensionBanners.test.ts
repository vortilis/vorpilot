/**
 * ExtensionBanners — renders the installed extension's layout banners in
 * their order, and nothing when no extension (or none of its banners) is
 * installed.
 */
import { describe, it, expect, afterEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { mount } from '@vue/test-utils'
import { installExtension, resetExtension } from '@/extensions/registry'
import ExtensionBanners from '../ExtensionBanners.vue'

const banner = (text: string) => defineComponent({ render: () => h('div', { class: 'banner' }, text) })

describe('ExtensionBanners', () => {
  afterEach(() => resetExtension())

  it('renders nothing without an extension', () => {
    expect(mount(ExtensionBanners).findAll('.banner')).toHaveLength(0)
  })

  it("renders the extension's banners in order", () => {
    installExtension({ layoutBanners: [banner('first'), banner('second')] })
    const texts = mount(ExtensionBanners).findAll('.banner').map((b) => b.text())
    expect(texts).toEqual(['first', 'second'])
  })
})
