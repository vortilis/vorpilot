/**
 * commandParser.clusters.test.ts — `ctx` autocomplete over cluster options.
 *
 * getCommandSuggestions accepts plain context strings (the original form, kept
 * for direct clusters) and { context, label } options (remote clusters, whose
 * context is an opaque key). The suggestion shows and matches the label
 * and executes by context.
 */
import { describe, it, expect } from 'vitest'
import { getCommandSuggestions, parseCommand, type ClusterOption } from '@/services/commandParser'

const REMOTE: ClusterOption = { context: 'remote-0b6c1f5e', label: 'spoke-west' }

describe('commandParser — ctx suggestions', () => {
  it('plain strings keep the original suggestion shape', () => {
    const s = getCommandSuggestions('ctx ', { clusters: ['staging', 'prod'] })
    expect(s).toEqual([
      { label: 'ctx prod', value: 'ctx prod', description: 'Switch to prod', category: 'Context', icon: 'server' },
      { label: 'ctx staging', value: 'ctx staging', description: 'Switch to staging', category: 'Context', icon: 'server' },
    ])
  })

  it('a remote option shows its label and executes its context', () => {
    const s = getCommandSuggestions('ctx ', { clusters: ['prod', REMOTE] })
    const remote = s.find(x => x.value === 'ctx remote-0b6c1f5e')
    expect(remote).toMatchObject({ label: 'ctx spoke-west', description: 'Switch to spoke-west' })
  })

  it('sorts by label, mixing strings and options', () => {
    const s = getCommandSuggestions('ctx ', { clusters: ['zeta', REMOTE, 'alpha'] })
    expect(s.map(x => x.label)).toEqual(['ctx alpha', 'ctx spoke-west', 'ctx zeta'])
  })

  it('searches by display name', () => {
    const s = getCommandSuggestions('ctx spoke', { clusters: ['prod', REMOTE] })
    expect(s.map(x => x.value)).toEqual(['ctx remote-0b6c1f5e'])
  })

  it('still matches the context, which Tab puts into the input', () => {
    const s = getCommandSuggestions('ctx remote-0b6c', { clusters: ['prod', REMOTE] })
    expect(s.map(x => x.label)).toEqual(['ctx spoke-west'])
  })

  it('a typed ctx <name> parses to the name, which the palette resolves to a context', () => {
    // parseCommand is catalog-agnostic and lowercases; resolution by display
    // name happens in CommandPaletteHeader.switchContext (findTypedCluster).
    expect(parseCommand('ctx SPOKE-West')).toMatchObject({ type: 'context', context: 'spoke-west', valid: true })
  })

  it('keeps a display name with spaces as one argument', () => {
    expect(parseCommand('ctx Test  Cluster')).toMatchObject({
      type: 'context', context: 'test  cluster', valid: true,
    })
    const suggestions = getCommandSuggestions('ctx Test  Clus', {
      clusters: [{ context: REMOTE.context, label: 'Test  Cluster' }],
    })
    expect(suggestions.map(s => s.value)).toEqual([`ctx ${REMOTE.context}`])
  })
})
