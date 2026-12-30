/**
 * useAppEdition.core.test.ts — the core alone: with no extension
 * installed the Wails binary is Desktop and a browser is Server CE, known at
 * once, behind its OIDC perimeter, without port-forward or a user block; then
 * an extension's source — known or not yet — and Wails overriding it.
 */
import { describe, test, expect, vi, beforeEach } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, reactive } from 'vue'
import { useAppEdition } from '@/composables/useAppEdition'
import * as platformModule from '@/composables/usePlatform'
import type { EditionFacts } from '@/extensions/types'
import { useExtension } from '@/test/extension'

function mountComposable() {
  let result: ReturnType<typeof useAppEdition> | undefined
  mount(defineComponent({
    setup() {
      result = useAppEdition()
      return {}
    },
    template: '<div />',
  }))
  return result!
}

function snapshot(edition: ReturnType<typeof useAppEdition>) {
  return {
    known: edition.known.value,
    hasLogout: edition.hasLogout.value,
    portForwardAvailable: edition.portForwardAvailable.value,
    showsUser: edition.showsUser.value,
    editionLabel: edition.editionLabel.value,
    footerLabel: edition.footerLabel.value,
  }
}

describe('useAppEdition — the core alone', () => {
  useExtension({})

  beforeEach(() => {
    vi.restoreAllMocks()
  })

  test('Desktop (Wails): known, no logout, port-forward, no label, no user block', () => {
    vi.spyOn(platformModule, 'isDesktopMode').mockReturnValue(true)
    expect(snapshot(mountComposable())).toEqual({
      known: true, hasLogout: false, portForwardAvailable: true, showsUser: false,
      editionLabel: '', footerLabel: null,
    })
  })

  test('a browser is Server CE at once: logout, no port-forward, "Server CE", no user block', () => {
    vi.spyOn(platformModule, 'isDesktopMode').mockReturnValue(false)
    expect(snapshot(mountComposable())).toEqual({
      known: true, hasLogout: true, portForwardAvailable: false, showsUser: false,
      editionLabel: 'Server CE', footerLabel: null,
    })
  })
})

describe('useAppEdition — an extension decides', () => {
  const facts = reactive<EditionFacts>({
    known: true,
    label: 'Ext',
    portForward: true,
    userBlock: true,
    oidc: true,
    footerLabel: { text: 'Trial: 3d', tone: 'warning' },
  })
  useExtension({ edition: () => ({ ...facts }) })

  beforeEach(() => {
    vi.restoreAllMocks()
    Object.assign(facts, { known: true, label: 'Ext', portForward: true, userBlock: true, oidc: true })
  })

  test('its facts drive every capability', () => {
    vi.spyOn(platformModule, 'isDesktopMode').mockReturnValue(false)
    expect(snapshot(mountComposable())).toEqual({
      known: true, hasLogout: true, portForwardAvailable: true, showsUser: true,
      editionLabel: 'Ext', footerLabel: { text: 'Trial: 3d', tone: 'warning' },
    })
  })

  test('not known yet: only the perimeter shows, nothing is offered; then it follows the source', () => {
    vi.spyOn(platformModule, 'isDesktopMode').mockReturnValue(false)
    facts.known = false
    const edition = mountComposable()
    expect(snapshot(edition)).toMatchObject({
      known: false, hasLogout: true, portForwardAvailable: false, showsUser: false, editionLabel: '',
      footerLabel: null,
    })

    facts.known = true
    expect(edition.known.value).toBe(true)
    expect(edition.portForwardAvailable.value).toBe(true)
    expect(edition.showsUser.value).toBe(true)
    expect(edition.editionLabel.value).toBe('Ext')
  })

  test('the Wails binary stays Desktop whatever the source says', () => {
    vi.spyOn(platformModule, 'isDesktopMode').mockReturnValue(true)
    facts.known = false
    facts.portForward = false
    expect(snapshot(mountComposable())).toMatchObject({
      known: true, hasLogout: false, portForwardAvailable: true, showsUser: false, editionLabel: '',
      footerLabel: null,
    })
  })
})
