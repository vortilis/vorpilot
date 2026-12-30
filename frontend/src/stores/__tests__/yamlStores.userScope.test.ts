/**
 * yamlStores.userScope.test.ts — the YAML editor's history and templates where
 * people are told apart: each person has their own, nothing is read or written
 * before they are named, and what was done meanwhile is theirs. The history
 * everyone of the browser shared is dropped; the templates, which somebody
 * wrote, go to the first person named and to nobody after them.
 */
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { nextTick } from 'vue'
import { createPinia, setActivePinia } from 'pinia'
import { installExtension, resetExtension } from '@/extensions/registry'
import { fakeIdentity } from '@/test/extension'

const platform = vi.hoisted(() => ({ desktop: false }))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => platform.desktop, isMac: () => false }))

import { useYamlEditorHistoryStore } from '../yamlEditorHistoryStore'
import { useYamlTemplatesStore } from '../yamlTemplatesStore'

const DEV = 'dev@example.com'
const QA = 'qa@example.com'
const HISTORY = 'vorp:yaml-history'
const TEMPLATES = 'vorp:yaml-templates'

let identity = fakeIdentity()

/** The page as `user` loads it; the user is named when `name` runs. */
function open(user: string) {
  setActivePinia(createPinia())
  identity = fakeIdentity({ perUser: null })
  installExtension({ identity: identity.source })
  const stores = { history: useYamlEditorHistoryStore(), templates: useYamlTemplatesStore() }
  return {
    ...stores,
    async name() {
      Object.assign(identity.facts, { perUser: true, user, known: true })
      await nextTick()
    },
  }
}

const did = (name: string) => ({
  timestamp: 1, templateId: null, templateName: null, action: 'deploy' as const, result: 'success' as const,
  resourceList: [{ kind: 'ConfigMap', name }], manifest: `kind: ConfigMap\nmetadata:\n  name: ${name}\n`,
})
const names = (page: ReturnType<typeof open>) => page.history.entries.map(e => e.resourceList[0].name)
const templateNames = (page: ReturnType<typeof open>) => page.templates.templates.map(t => t.shortName)

beforeEach(() => {
  localStorage.clear()
  platform.desktop = false
})
afterEach(() => {
  localStorage.clear()
  resetExtension()
})

describe('the next person in the same browser', () => {
  it('sees neither what the one before applied nor their templates', async () => {
    const dev = open(DEV)
    await dev.name()
    dev.history.addEntry(did('dev-config'))
    dev.templates.add('devs own', 'kind: Pod')
    dev.templates.updateContent('shellPod', 'kind: Pod # edited by dev')

    const qa = open(QA)
    await qa.name()
    expect(names(qa)).toEqual([])
    expect(templateNames(qa)).toEqual([])
    expect(qa.templates.isBuiltinModified('shellPod')).toBe(false)

    const back = open(DEV)
    await back.name()
    expect(names(back)).toEqual(['dev-config'])
    expect(templateNames(back)).toEqual(['devs own'])
    expect(back.templates.getByShortName('shellPod')?.content).toBe('kind: Pod # edited by dev')
  })
})

describe('what the browser shared before', () => {
  beforeEach(() => {
    localStorage.setItem(HISTORY, JSON.stringify([{ ...did('somebody'), id: 'old', manifestPreview: '' }]))
    localStorage.setItem(TEMPLATES, JSON.stringify([{ shortName: 'handmade', content: 'kind: Pod' }]))
    localStorage.setItem(`${TEMPLATES}-order`, JSON.stringify(['handmade']))
    localStorage.setItem('vorp:default-template-modified', 'kind: Pod # edited')
  })

  it('is not shown before the person is named', () => {
    const page = open(DEV)
    expect(names(page)).toEqual([])
    expect(templateNames(page)).toEqual([])
  })

  it('the history goes; the templates become the first person\'s, and nobody\'s after them', async () => {
    const dev = open(DEV)
    await dev.name()
    expect(names(dev)).toEqual([])
    expect(templateNames(dev)).toEqual(['handmade'])
    expect(dev.templates.otherTemplatesOrder).toEqual(['handmade'])
    expect(dev.templates.isBuiltinModified('debugPod')).toBe(true)
    for (const shared of [HISTORY, TEMPLATES, `${TEMPLATES}-order`, 'vorp:default-template-modified']) {
      expect(localStorage.getItem(shared)).toBeNull()
    }

    const qa = open(QA)
    await qa.name()
    expect(templateNames(qa)).toEqual([])
    expect(qa.templates.isBuiltinModified('debugPod')).toBe(false)
  })

  it('does not replace templates the person has already', async () => {
    localStorage.setItem(`${TEMPLATES}:${DEV}`, JSON.stringify([{ shortName: 'mine', content: 'kind: Pod' }]))
    const dev = open(DEV)
    await dev.name()
    expect(templateNames(dev)).toEqual(['mine'])
    expect(localStorage.getItem(TEMPLATES)).toBeNull()
  })

  it('stays where it is on Desktop', () => {
    platform.desktop = true
    const page = open('')
    expect(names(page)).toEqual(['somebody'])
    expect(templateNames(page)).toEqual(['handmade'])
    page.history.addEntry(did('mine'))
    expect(JSON.parse(localStorage.getItem(HISTORY)!)).toHaveLength(2)
  })
})

describe('what is done before the person is named', () => {
  it('waits, and then joins what they have', async () => {
    localStorage.setItem(`${HISTORY}:${DEV}`, JSON.stringify([{ ...did('before'), id: 'b', manifestPreview: '' }]))
    localStorage.setItem(`${TEMPLATES}:${DEV}`, JSON.stringify([{ shortName: 'mine', content: 'kind: Pod', macroNumber: 2 }]))
    const dev = open(DEV)
    dev.history.addEntry(did('early'))
    dev.templates.add('early', 'kind: Pod')
    dev.templates.assignMacro('early', 2)
    dev.templates.add('mine', 'kind: Pod # the stored one stays')
    dev.templates.updateContent('shellPod', 'kind: Pod # edited early')
    expect(localStorage.length).toBe(2)

    await dev.name()
    expect(names(dev)).toEqual(['early', 'before'])
    expect(dev.templates.templates).toEqual([
      { shortName: 'mine', content: 'kind: Pod', macroNumber: 2 },
      { shortName: 'early', content: 'kind: Pod', macroNumber: undefined }, // 2 is taken
    ])

    const again = open(DEV)
    await again.name()
    expect(names(again)).toEqual(['early', 'before'])
    expect(templateNames(again)).toEqual(['mine', 'early'])
    expect(again.templates.getByShortName('shellPod')?.content).toBe('kind: Pod # edited early')
  })
})
