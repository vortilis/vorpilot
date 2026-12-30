/**
 * yamlTemplatesStore.builtin.test.ts — the two built-in templates:
 * the built-in mode (default rule per deployment and identity, explicit choice
 * stored per user, refused while the identity is unknown), separate edits and
 * Restore per built-in, built-ins locked against rename / delete / macro moves,
 * the migration of a user template that took the new built-in name, sizes, and
 * slot 1 following the effective mode.
 */
import { describe, it, expect, beforeEach, afterEach, vi } from 'vitest'
import { nextTick } from 'vue'
import { setActivePinia, createPinia } from 'pinia'
import { installExtension, resetExtension } from '@/extensions/registry'
import { fakeIdentity } from '@/test/extension'

const platform = vi.hoisted(() => ({ desktop: false }))
vi.mock('@/composables/usePlatform', () => ({ isDesktopMode: () => platform.desktop, isMac: () => false }))

import { useYamlTemplatesStore } from '../yamlTemplatesStore'

const MODE_KEY = 'vorp:debug-pod-mode'

// perUser null = the deployment is not known yet.
let identity = fakeIdentity({ perUser: null })

function freshIdentity() {
  identity = fakeIdentity({ perUser: null })
  installExtension({ identity: identity.source })
}

function desktop() {
  platform.desktop = true
}

async function serverCE() {
  identity.facts.perUser = false
  await nextTick()
}

async function serverWithUsers() {
  identity.facts.perUser = true
  await nextTick()
}

async function signIn(user: string, isAdmin: boolean) {
  identity.facts.user = user
  identity.facts.isAdmin = isAdmin
  identity.facts.known = true
  await nextTick()
}

beforeEach(() => {
  localStorage.clear()
  setActivePinia(createPinia())
  platform.desktop = false
  freshIdentity()
})
afterEach(() => {
  localStorage.clear()
  resetExtension()
})

describe('built-in mode — default rule', () => {
  it('Desktop → Node at once, whatever the facts say (isAdmin still null)', () => {
    desktop()
    const store = useYamlTemplatesStore()
    expect(identity.facts.isAdmin).toBeNull()
    expect(store.effectiveBuiltinMode).toBe('node')
  })

  it('Server CE → Node', async () => {
    const store = useYamlTemplatesStore()
    await serverCE()
    expect(store.effectiveBuiltinMode).toBe('node')
  })

  it('unknown identity → Shell: deployment not known yet, and before the user is named despite an isAdmin stand-in', async () => {
    const store = useYamlTemplatesStore()
    expect(store.effectiveBuiltinMode).toBe('shell') // deployment not known
    identity.facts.isAdmin = true // the extension's stand-in before the answer
    await serverWithUsers()
    expect(store.effectiveBuiltinMode).toBe('shell')
  })

  it('people told apart → by isAdmin once the user is named', async () => {
    const store = useYamlTemplatesStore()
    await serverWithUsers()
    await signIn('admin@corp.com', true)
    expect(store.effectiveBuiltinMode).toBe('node')
    identity.facts.isAdmin = false
    expect(store.effectiveBuiltinMode).toBe('shell')
  })

  it('a server answer without a user (known, no user) stays unknown → Shell', async () => {
    const store = useYamlTemplatesStore()
    await serverWithUsers()
    identity.facts.known = true
    identity.facts.isAdmin = false
    await nextTick()
    expect(store.effectiveBuiltinMode).toBe('shell')
  })
})

describe('built-in mode — explicit choice', () => {
  it('is refused while the identity is unknown', async () => {
    const store = useYamlTemplatesStore()
    await serverWithUsers()
    expect(store.canSetBuiltinMode).toBe(false)
    expect(store.setBuiltinMode('node')).toBe(false)
    expect(store.effectiveBuiltinMode).toBe('shell')
    expect(Object.keys(localStorage).filter((k) => k.startsWith(MODE_KEY))).toEqual([])
  })

  it('overrides the default and is stored per user on a server that tells people apart', async () => {
    const store = useYamlTemplatesStore()
    await serverWithUsers()
    await signIn('admin@corp.com', true)
    expect(store.setBuiltinMode('shell')).toBe(true)
    expect(store.effectiveBuiltinMode).toBe('shell')
    expect(localStorage.getItem(`${MODE_KEY}:admin@corp.com`)).toBe('shell')

    // Another person on the same browser: their own default, not the admin's choice.
    setActivePinia(createPinia())
    freshIdentity()
    const other = useYamlTemplatesStore()
    await serverWithUsers()
    await signIn('ops@corp.com', true)
    expect(other.effectiveBuiltinMode).toBe('node')
  })

  it('is read back for the same person', async () => {
    localStorage.setItem(`${MODE_KEY}:dev@corp.com`, 'node')
    const store = useYamlTemplatesStore()
    await serverWithUsers()
    await signIn('dev@corp.com', false)
    expect(store.effectiveBuiltinMode).toBe('node')
  })

  it('uses one shared key on Desktop and ignores a stored value that is not a mode', () => {
    desktop()
    localStorage.setItem(MODE_KEY, 'bogus')
    const store = useYamlTemplatesStore()
    expect(store.effectiveBuiltinMode).toBe('node')
    expect(store.setBuiltinMode('shell')).toBe(true)
    expect(localStorage.getItem(MODE_KEY)).toBe('shell')
  })
})

describe('built-in templates — content', () => {
  beforeEach(() => desktop())

  it('lists both built-ins first, both isDefault', () => {
    const store = useYamlTemplatesStore()
    store.add('myTpl', 'content')
    expect(store.sortedTemplates.map((t) => t.shortName)).toEqual(['debugPod', 'shellPod', 'myTpl'])
    expect(store.builtinTemplates.every((t) => t.isDefault && t.macroNumber === 1)).toBe(true)
  })

  it('keeps separate edits per built-in and restores each on its own', () => {
    const store = useYamlTemplatesStore()
    const shellOriginal = store.getDefaultTemplateOriginalContent('shellPod')
    expect(shellOriginal).toContain('kind: RoleBinding')

    expect(store.updateContent('debugPod', 'node edit')).toBe(true)
    expect(store.updateContent('shellPod', 'shell edit')).toBe(true)
    expect(localStorage.getItem('vorp:default-template-modified')).toBe('node edit')
    expect(localStorage.getItem('vorp:shell-template-modified')).toBe('shell edit')
    expect(store.isBuiltinModified('debugPod')).toBe(true)
    expect(store.isBuiltinModified('shellPod')).toBe(true)

    store.restoreDefaultTemplate('shellPod')
    expect(store.getByShortName('shellPod')?.content).toBe(shellOriginal)
    expect(store.isBuiltinModified('shellPod')).toBe(false)
    expect(localStorage.getItem('vorp:shell-template-modified')).toBeNull()
    expect(store.getByShortName('debugPod')?.content).toBe('node edit')
  })

  it('reloads each built-in\'s edits', () => {
    localStorage.setItem('vorp:shell-template-modified', 'saved shell')
    const store = useYamlTemplatesStore()
    expect(store.getByShortName('shellPod')?.content).toBe('saved shell')
    expect(store.isBuiltinModified('debugPod')).toBe(false)
  })

  it('refuses rename, delete and macro moves for both built-ins', () => {
    const store = useYamlTemplatesStore()
    for (const name of ['debugPod', 'shellPod']) {
      expect(store.update(name, 'renamed')).toBe(false)
      store.remove(name)
      store.assignMacro(name, 5)
      store.clearMacro(name)
      expect(store.getByShortName(name)?.macroNumber).toBe(1)
      expect(store.isDefaultTemplate(name)).toBe(true)
    }
    expect(store.templates).toEqual([])
  })

  it('treats both built-in names as taken', () => {
    const store = useYamlTemplatesStore()
    expect(store.isDuplicateShortName('ShellPod')).toBe(true)
    expect(store.isDuplicateShortName('debugpod')).toBe(true)
    expect(store.add('shellPod', 'x')).toBe(false)
  })

  it('counts both built-ins in the sizes', () => {
    const store = useYamlTemplatesStore()
    expect(store.templateSizes.filter((s) => s.isDefault).map((s) => s.shortName).sort()).toEqual(['debugPod', 'shellPod'])
  })
})

describe('built-in templates — migration of a user template named shellPod', () => {
  beforeEach(() => desktop())

  it('renames it to the first free shellPod-N, keeping content, macro and order', () => {
    localStorage.setItem('vorp:yaml-templates', JSON.stringify([
      { shortName: 'ShellPod', content: 'mine', macroNumber: 3 },
      { shortName: 'shellPod-1', content: 'other' },
      { shortName: 'notes', content: 'n' },
    ]))
    localStorage.setItem('vorp:yaml-templates-order', JSON.stringify(['notes', 'ShellPod', 'shellPod-1']))

    const store = useYamlTemplatesStore()

    const migrated = store.templates.find((t) => t.content === 'mine')!
    expect(migrated.shortName).toBe('shellPod-2')
    expect(migrated.macroNumber).toBe(3)
    expect(store.getByShortName('shellPod')?.isDefault).toBe(true)
    expect(JSON.parse(localStorage.getItem('vorp:yaml-templates')!).map((t: { shortName: string }) => t.shortName))
      .toEqual(['shellPod-2', 'shellPod-1', 'notes'])
    expect(JSON.parse(localStorage.getItem('vorp:yaml-templates-order')!)).toEqual(['notes', 'shellPod-2', 'shellPod-1'])
  })
})

describe('slot 1', () => {
  it('follows the effective mode', async () => {
    const store = useYamlTemplatesStore()
    await serverWithUsers()
    await signIn('dev@corp.com', false)
    expect(store.effectiveBuiltinMode).toBe('shell')
    expect(store.getByMacroNumber(1)?.shortName).toBe('shellPod')
    expect(store.getMacroOwnerShortName(1)).toBe('shellPod')
    expect(store.macroTemplates[0].shortName).toBe('shellPod')

    store.setBuiltinMode('node')
    expect(store.getByMacroNumber(1)?.shortName).toBe('debugPod')
    expect(store.macroTemplates[0].shortName).toBe('debugPod')
    expect(store.getBuiltin('shell').shortName).toBe('shellPod')
  })
})
