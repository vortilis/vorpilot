/**
 * Tests for parseViewFilters and buildEffectivePath utilities
 *
 * parseViewFilters() extracts filter metadata from a view path string.
 * buildEffectivePath() merges/removes the text filter param in a route path.
 */
import { describe, test, expect } from 'vitest'
import { parseViewFilters, buildEffectivePath, stripDrilldownParam } from '../parseViewFilters'

describe('parseViewFilters', () => {
  // ===========================================================================
  // empty / no filters
  // ===========================================================================

  describe('empty / no filters', () => {
    test('returns zero counts for empty path', () => {
      const result = parseViewFilters('')

      expect(result.labelCount).toBe(0)
      expect(result.fieldCount).toBe(0)
      expect(result.hasDrilldown).toBe(false)
      expect(result.drilldownLabel).toBeNull()
      expect(result.hasTextFilter).toBe(false)
      expect(result.textFilter).toBeNull()
      expect(result.labelFilters).toHaveLength(0)
      expect(result.fieldFilters).toHaveLength(0)
    })

    test('returns zero counts for path without query string', () => {
      const result = parseViewFilters('/c/prod/pods')

      expect(result.labelCount).toBe(0)
      expect(result.fieldCount).toBe(0)
      expect(result.hasDrilldown).toBe(false)
      expect(result.hasTextFilter).toBe(false)
    })

    test('returns zero counts for path with only ns param', () => {
      const result = parseViewFilters('/c/prod/pods?ns=default')

      expect(result.labelCount).toBe(0)
      expect(result.fieldCount).toBe(0)
      expect(result.hasDrilldown).toBe(false)
      expect(result.hasTextFilter).toBe(false)
    })
  })

  // ===========================================================================
  // label filters
  // ===========================================================================

  describe('label filters', () => {
    test('counts single label filter', () => {
      const result = parseViewFilters('/c/prod/pods?labelSelector=app%3Dnginx')

      expect(result.labelCount).toBe(1)
      expect(result.labelFilters).toHaveLength(1)
    })

    test('counts multiple label filters (comma-separated)', () => {
      // app=nginx,env!=dev -> 2 conditions
      const result = parseViewFilters('/c/prod/pods?labelSelector=app%3Dnginx%2Cenv%21%3Ddev')

      expect(result.labelCount).toBe(2)
      expect(result.labelFilters).toHaveLength(2)
    })

    test('expands in() to multiple conditions', () => {
      // app in (nginx,redis) -> 2 LabelFilter entries (one per value)
      const result = parseViewFilters('/c/prod/pods?labelSelector=app+in+(nginx%2Credis)')

      expect(result.labelCount).toBe(2)
    })

    test('populates labelFilters array for tooltip detail', () => {
      const result = parseViewFilters('/c/prod/pods?labelSelector=app%3Dnginx')

      expect(result.labelFilters[0].key).toBe('app')
      expect(result.labelFilters[0].value).toBe('nginx')
      expect(result.labelFilters[0].type).toBe('equals')
    })

    test('parses notEquals label filter', () => {
      const result = parseViewFilters('/c/prod/pods?labelSelector=env%21%3Ddev')

      expect(result.labelCount).toBe(1)
      expect(result.labelFilters[0].type).toBe('notEquals')
      expect(result.labelFilters[0].key).toBe('env')
      expect(result.labelFilters[0].value).toBe('dev')
    })

    test('parses exists label filter (bare key)', () => {
      const result = parseViewFilters('/c/prod/pods?labelSelector=tier')

      expect(result.labelCount).toBe(1)
      expect(result.labelFilters[0].type).toBe('exists')
      expect(result.labelFilters[0].key).toBe('tier')
    })
  })

  // ===========================================================================
  // field filters
  // ===========================================================================

  describe('field filters', () => {
    test('counts single field filter', () => {
      const result = parseViewFilters('/c/prod/pods?fieldSelector=status.phase%3DRunning')

      expect(result.fieldCount).toBe(1)
      expect(result.fieldFilters).toHaveLength(1)
    })

    test('returns correct field filter detail', () => {
      const result = parseViewFilters('/c/prod/pods?fieldSelector=status.phase%3DRunning')

      expect(result.fieldFilters[0].key).toBe('status.phase')
      expect(result.fieldFilters[0].value).toBe('Running')
      expect(result.fieldFilters[0].type).toBe('equals')
    })

    test('counts multiple field filters', () => {
      const result = parseViewFilters(
        '/c/prod/pods?fieldSelector=status.phase%3DRunning%2Cspec.nodeName%3Dnode1'
      )

      expect(result.fieldCount).toBe(2)
    })

    test('parses notEquals field filter', () => {
      const result = parseViewFilters('/c/prod/pods?fieldSelector=status.phase%21%3DFailed')

      expect(result.fieldCount).toBe(1)
      expect(result.fieldFilters[0].type).toBe('notEquals')
    })
  })

  // ===========================================================================
  // drilldown
  // ===========================================================================

  describe('drilldown', () => {
    test('detects drilldown presence', () => {
      const result = parseViewFilters('/c/prod/pods?drilldownFrom=deployments%2Fweb')

      expect(result.hasDrilldown).toBe(true)
    })

    test('builds capitalized drilldownLabel', () => {
      const result = parseViewFilters('/c/prod/pods?drilldownFrom=deployments%2Fweb')

      expect(result.drilldownLabel).toBe('Deployments/web')
    })

    test('returns hasDrilldown=false when param absent', () => {
      const result = parseViewFilters('/c/prod/pods?ns=default')

      expect(result.hasDrilldown).toBe(false)
      expect(result.drilldownLabel).toBeNull()
    })

    test('returns hasDrilldown=false when param is invalid format (no slash)', () => {
      // parseDrilldownFrom returns null when there is no slash separator
      const result = parseViewFilters('/c/prod/pods?drilldownFrom=invalid')

      expect(result.hasDrilldown).toBe(false)
      expect(result.drilldownLabel).toBeNull()
    })

    test('capitalizes multi-word sourceType (e.g. replicasets)', () => {
      const result = parseViewFilters('/c/prod/pods?drilldownFrom=replicasets%2Frs-abc')

      expect(result.drilldownLabel).toBe('Replicasets/rs-abc')
    })
  })

  // ===========================================================================
  // text filter
  // ===========================================================================

  describe('text filter', () => {
    test('detects text filter presence', () => {
      const result = parseViewFilters('/c/prod/pods?filter=nginx')

      expect(result.hasTextFilter).toBe(true)
      expect(result.textFilter).toBe('nginx')
    })

    test('returns hasTextFilter=false when param absent', () => {
      const result = parseViewFilters('/c/prod/pods?ns=default')

      expect(result.hasTextFilter).toBe(false)
      expect(result.textFilter).toBeNull()
    })

    test('returns hasTextFilter=false for empty filter param', () => {
      // filter= with no value: params.get returns '' which is falsy -> || null = null
      const result = parseViewFilters('/c/prod/pods?filter=')

      expect(result.hasTextFilter).toBe(false)
      expect(result.textFilter).toBeNull()
    })
  })

  // ===========================================================================
  // URL encoding
  // ===========================================================================

  describe('URL encoding', () => {
    test('decodes URL-encoded params (%3D = =, %2C = ",", %21 = !)', () => {
      // labelSelector=app=nginx is encoded as app%3Dnginx
      const result = parseViewFilters('/c/prod/pods?labelSelector=app%3Dnginx')

      expect(result.labelCount).toBe(1)
      expect(result.labelFilters[0].key).toBe('app')
      expect(result.labelFilters[0].value).toBe('nginx')
    })

    test('handles path with multiple query params (ns + labelSelector)', () => {
      // route.fullPath from vue-router never includes # prefix even with createWebHashHistory
      const result = parseViewFilters('/c/prod/pods?ns=default&labelSelector=app%3Dnginx')

      expect(result.labelCount).toBe(1)
      expect(result.labelFilters[0].key).toBe('app')
    })

    test('handles complex URL with multiple encoded params', () => {
      const result = parseViewFilters(
        '/c/prod/pods?ns=default&labelSelector=app%3Dnginx%2Cenv%21%3Ddev&fieldSelector=status.phase%3DRunning'
      )

      expect(result.labelCount).toBe(2)
      expect(result.fieldCount).toBe(1)
    })
  })

  // ===========================================================================
  // combined filters
  // ===========================================================================

  describe('combined filters', () => {
    test('parses all filter types simultaneously', () => {
      const result = parseViewFilters(
        '/c/prod/pods?labelSelector=app%3Dnginx&fieldSelector=status.phase%3DRunning&drilldownFrom=deployments%2Fweb&filter=nginx'
      )

      expect(result.labelCount).toBe(1)
      expect(result.fieldCount).toBe(1)
      expect(result.hasDrilldown).toBe(true)
      expect(result.drilldownLabel).toBe('Deployments/web')
      expect(result.hasTextFilter).toBe(true)
      expect(result.textFilter).toBe('nginx')
    })
  })
})

describe('buildEffectivePath', () => {
  test('inserts filter param into path without existing filter', () => {
    const result = buildEffectivePath('/c/prod/pods?ns=default', 'nginx')

    expect(result).toBe('/c/prod/pods?ns=default&filter=nginx')
  })

  test('replaces existing filter param', () => {
    const result = buildEffectivePath('/c/prod/pods?filter=old', 'new')

    expect(result).toBe('/c/prod/pods?filter=new')
  })

  test('removes filter param when filterText is empty string', () => {
    const result = buildEffectivePath('/c/prod/pods?ns=default&filter=nginx', '')

    expect(result).toBe('/c/prod/pods?ns=default')
  })

  test('returns path unchanged when no filter and text is empty', () => {
    const result = buildEffectivePath('/c/prod/pods?ns=default', '')

    expect(result).toBe('/c/prod/pods?ns=default')
  })

  test('handles path with no query string', () => {
    const result = buildEffectivePath('/c/prod/pods', 'nginx')

    expect(result).toBe('/c/prod/pods?filter=nginx')
  })

  test('handles path with no query string and empty filterText', () => {
    const result = buildEffectivePath('/c/prod/pods', '')

    expect(result).toBe('/c/prod/pods')
  })

  test('preserves all other query params when inserting filter', () => {
    const result = buildEffectivePath(
      '/c/prod/pods?ns=default&labelSelector=app%3Dnginx',
      'web'
    )

    // All params preserved, filter appended
    expect(result).toContain('ns=default')
    expect(result).toContain('labelSelector=')
    expect(result).toContain('filter=web')
  })

  test('preserves all other query params when removing filter', () => {
    const result = buildEffectivePath(
      '/c/prod/pods?ns=default&filter=old&labelSelector=app%3Dnginx',
      ''
    )

    expect(result).toContain('ns=default')
    expect(result).toContain('labelSelector=')
    expect(result).not.toContain('filter=')
  })
})

describe('stripDrilldownParam', () => {
  test('removes drilldownFrom, keeps other params', () => {
    const result = stripDrilldownParam(
      '/c/prod/pods?ns=default&drilldownFrom=deployments/web&labelSelector=app%3Dweb'
    )
    expect(result).toContain('ns=default')
    expect(result).toContain('labelSelector=')
    expect(result).not.toContain('drilldownFrom')
  })

  test('returns path unchanged when no drilldownFrom', () => {
    const result = stripDrilldownParam('/c/prod/pods?ns=default&filter=nginx')
    expect(result).toBe('/c/prod/pods?ns=default&filter=nginx')
  })

  test('handles path with only drilldownFrom param', () => {
    const result = stripDrilldownParam('/c/prod/pods?drilldownFrom=nodes/worker-1')
    expect(result).toBe('/c/prod/pods')
  })

  test('handles path without query string', () => {
    const result = stripDrilldownParam('/c/prod/pods')
    expect(result).toBe('/c/prod/pods')
  })
})
