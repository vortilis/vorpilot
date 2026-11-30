/**
 * labelSelectorParser.test.ts
 *
 * Unit tests for parseLabelSelector() — K8s label selector string → LabelFilter[].
 * Tests cover all syntax forms, edge cases, and error handling.
 */
import { describe, test, expect } from 'vitest'
import { parseLabelSelector } from '../labelSelectorParser'

describe('parseLabelSelector', () => {
  describe('empty input', () => {
    test('returns [] for empty string', () => {
      expect(parseLabelSelector('')).toEqual([])
    })

    test('returns [] for whitespace-only string', () => {
      expect(parseLabelSelector('   ')).toEqual([])
    })
  })

  describe('equals (key=value)', () => {
    test('parses simple equals', () => {
      const result = parseLabelSelector('app=nginx')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'equals' })
    })

    test('parses empty value (key=)', () => {
      const result = parseLabelSelector('app=')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: '', type: 'equals' })
    })

    test('parses value with special chars', () => {
      const result = parseLabelSelector('app=nginx-1.2')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx-1.2', type: 'equals' })
    })
  })

  describe('notEquals (key!=value)', () => {
    test('parses notEquals', () => {
      const result = parseLabelSelector('app!=nginx')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'notEquals' })
    })

    test('parses notEquals with empty value', () => {
      const result = parseLabelSelector('app!=')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: '', type: 'notEquals' })
    })
  })

  describe('exists (bare key)', () => {
    test('parses bare key as exists', () => {
      const result = parseLabelSelector('tier')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'tier', type: 'exists' })
    })

    test('value is undefined for exists', () => {
      const result = parseLabelSelector('tier')
      expect(result[0].value).toBeUndefined()
    })
  })

  describe('notExists (!key)', () => {
    test('parses !key as notExists', () => {
      const result = parseLabelSelector('!deprecated')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'deprecated', type: 'notExists' })
    })

    test('value is undefined for notExists', () => {
      const result = parseLabelSelector('!deprecated')
      expect(result[0].value).toBeUndefined()
    })
  })

  describe('in operator (key in (v1,v2))', () => {
    test('expands to multiple equals filters', () => {
      const result = parseLabelSelector('app in (nginx,redis)')
      expect(result).toHaveLength(2)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'equals' })
      expect(result[1]).toMatchObject({ key: 'app', value: 'redis', type: 'equals' })
    })

    test('single value in parens', () => {
      const result = parseLabelSelector('app in (nginx)')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'equals' })
    })

    test('three values', () => {
      const result = parseLabelSelector('app in (a,b,c)')
      expect(result).toHaveLength(3)
    })

    test('does not assume values are sorted', () => {
      const result = parseLabelSelector('app in (zebra,alpha)')
      expect(result).toHaveLength(2)
      expect(result[0].value).toBe('zebra')
      expect(result[1].value).toBe('alpha')
    })

    test('trims whitespace inside parens', () => {
      const result = parseLabelSelector('app in ( nginx , redis )')
      expect(result).toHaveLength(2)
      expect(result[0].value).toBe('nginx')
      expect(result[1].value).toBe('redis')
    })

    test('case insensitive IN operator', () => {
      const result = parseLabelSelector('app IN (nginx,redis)')
      expect(result).toHaveLength(2)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'equals' })
      expect(result[1]).toMatchObject({ key: 'app', value: 'redis', type: 'equals' })
    })
  })

  describe('notin operator (key notin (v1,v2))', () => {
    test('expands to multiple notEquals filters', () => {
      const result = parseLabelSelector('env notin (dev,staging)')
      expect(result).toHaveLength(2)
      expect(result[0]).toMatchObject({ key: 'env', value: 'dev', type: 'notEquals' })
      expect(result[1]).toMatchObject({ key: 'env', value: 'staging', type: 'notEquals' })
    })

    test('case insensitive NOTIN operator', () => {
      const result = parseLabelSelector('app NOTIN (a,b)')
      expect(result).toHaveLength(2)
      expect(result[0]).toMatchObject({ type: 'notEquals' })
      expect(result[1]).toMatchObject({ type: 'notEquals' })
    })

    test('mixed case Notin', () => {
      const result = parseLabelSelector('app Notin (a,b)')
      expect(result).toHaveLength(2)
      expect(result[0]).toMatchObject({ type: 'notEquals' })
    })
  })

  describe('comma as separator (outside parens only)', () => {
    test('splits top-level expressions by comma', () => {
      const result = parseLabelSelector('app=nginx,env!=dev')
      expect(result).toHaveLength(2)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'equals' })
      expect(result[1]).toMatchObject({ key: 'env', value: 'dev', type: 'notEquals' })
    })

    test('does not split inside in() parens', () => {
      const result = parseLabelSelector('app in (a,b),env=prod')
      expect(result).toHaveLength(3)
      expect(result[0]).toMatchObject({ key: 'app', value: 'a', type: 'equals' })
      expect(result[1]).toMatchObject({ key: 'app', value: 'b', type: 'equals' })
      expect(result[2]).toMatchObject({ key: 'env', value: 'prod', type: 'equals' })
    })

    test('complex mixed case', () => {
      // app in (nginx,redis),env notin (dev,staging),tier
      // → 2 equals (app), 2 notEquals (env), 1 exists (tier) = 5 filters
      const result = parseLabelSelector('app in (nginx,redis),env notin (dev,staging),tier')
      expect(result).toHaveLength(5)
    })
  })

  describe('multiple expressions', () => {
    test('parses all four types combined', () => {
      const result = parseLabelSelector('app=nginx,env!=dev,tier,!deprecated')
      expect(result).toHaveLength(4)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'equals' })
      expect(result[1]).toMatchObject({ key: 'env', value: 'dev', type: 'notEquals' })
      expect(result[2]).toMatchObject({ key: 'tier', type: 'exists' })
      expect(result[3]).toMatchObject({ key: 'deprecated', type: 'notExists' })
    })

    test('parses equals + exists', () => {
      const result = parseLabelSelector('app=nginx,tier')
      expect(result).toHaveLength(2)
    })

    test('parses complex combined filter with all operator types', () => {
      // app in (nginx,redis),env notin (dev,staging),tier,!deprecated,version=v2,region!=us-east
      // → 2 equals (app), 2 notEquals (env), 1 exists (tier),
      //   1 notExists (deprecated), 1 equals (version), 1 notEquals (region)
      const result = parseLabelSelector(
        'app in (nginx,redis),env notin (dev,staging),tier,!deprecated,version=v2,region!=us-east'
      )
      expect(result).toHaveLength(8)
      const equalsFilters = result.filter(f => f.type === 'equals')
      const notEqualsFilters = result.filter(f => f.type === 'notEquals')
      const existsFilters = result.filter(f => f.type === 'exists')
      const notExistsFilters = result.filter(f => f.type === 'notExists')
      expect(equalsFilters).toHaveLength(3)  // app(x2) + version
      expect(notEqualsFilters).toHaveLength(3)  // env(x2) + region
      expect(existsFilters).toHaveLength(1)
      expect(notExistsFilters).toHaveLength(1)
    })
  })

  describe('edge cases', () => {
    test('empty in() parens returns []', () => {
      const result = parseLabelSelector('app in ()')
      expect(result).toHaveLength(0)
    })

    test('value containing = sign', () => {
      // app=key=value → key:'app', value:'key=value'
      const result = parseLabelSelector('app=key=value')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: 'key=value', type: 'equals' })
    })

    test('value containing spaces after = is captured', () => {
      // Our regex captures everything after = for the value
      // "app=hello world" — the bare key check would fail (space), but = match captures all
      const result = parseLabelSelector('app=hello world')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: 'hello world', type: 'equals' })
    })
  })

  describe('error handling', () => {
    test('returns [] for !!!invalid (double-! key rejected)', () => {
      // !!! → notExists branch: key = "!!invalid" which starts with !, rejected
      const result = parseLabelSelector('!!!invalid')
      expect(result).toHaveLength(0)
    })

    test('returns [] for !!key (key starting with ! rejected)', () => {
      // !! → notExists branch: key = "!key" starts with !, rejected
      const result = parseLabelSelector('!!key')
      expect(result).toHaveLength(0)
    })

    test('skips invalid expression, keeps valid ones', () => {
      // "app=nginx,!!!" → 1 valid filter
      const result = parseLabelSelector('app=nginx,!!!invalid')
      expect(result).toHaveLength(1)
      expect(result[0]).toMatchObject({ key: 'app', value: 'nginx', type: 'equals' })
    })

    test('does not throw for any input', () => {
      expect(() => parseLabelSelector('!!!invalid')).not.toThrow()
      expect(() => parseLabelSelector('!!key')).not.toThrow()
      expect(() => parseLabelSelector('  ')).not.toThrow()
      expect(() => parseLabelSelector('in (broken')).not.toThrow()
      expect(() => parseLabelSelector('')).not.toThrow()
    })
  })

  describe('unique IDs', () => {
    test('all returned filters have unique id fields', () => {
      const result = parseLabelSelector('app in (nginx,redis),env=prod,tier,!deprecated')
      const ids = result.map(f => f.id)
      const uniqueIds = new Set(ids)
      expect(uniqueIds.size).toBe(ids.length)
    })

    test('all filters have defined id', () => {
      const result = parseLabelSelector('app=nginx')
      expect(result[0].id).toBeDefined()
      expect(typeof result[0].id).toBe('string')
      expect(result[0].id.length).toBeGreaterThan(0)
    })
  })

  describe('roundtrip with store serialization', () => {
    test('parseLabelSelector(labelSelector) produces equivalent filters', () => {
      // Critical integration test: parser must be the inverse of the serializer.
      // Strategy: build a selector string manually (same logic as labelSelector computed),
      // then parse it and compare key/value/type fields. IDs will differ.
      // Serializer sorts keys and values — parser preserves input order.
      // So we sort both sides before comparing.

      // The serializer produces: equals first, then notEquals, then exists, then notExists.
      // For this test we produce a known selector string and parse it back.
      const selectorString = 'app=nginx,env!=dev,tier,!deprecated'
      const parsed = parseLabelSelector(selectorString)

      expect(parsed).toHaveLength(4)

      // Re-serialize manually to verify roundtrip is stable
      // The serializer groups same-key equals into "key in (v1,v2)"
      // With one value per key it stays as "key=value"
      const reSerialize = (filters: typeof parsed): string => {
        const equalsMap = new Map<string, string[]>()
        const notEqualsMap = new Map<string, string[]>()
        const existsKeys: string[] = []
        const notExistsKeys: string[] = []
        for (const f of filters) {
          if (f.type === 'equals' && f.value !== undefined) {
            const v = equalsMap.get(f.key) ?? []
            v.push(f.value)
            equalsMap.set(f.key, v)
          } else if (f.type === 'notEquals' && f.value !== undefined) {
            const v = notEqualsMap.get(f.key) ?? []
            v.push(f.value)
            notEqualsMap.set(f.key, v)
          } else if (f.type === 'exists') {
            existsKeys.push(f.key)
          } else if (f.type === 'notExists') {
            notExistsKeys.push(f.key)
          }
        }
        const parts: string[] = []
        for (const [key, vals] of [...equalsMap.entries()].sort()) {
          parts.push(vals.length === 1 ? `${key}=${vals[0]}` : `${key} in (${[...vals].sort().join(',')})`)
        }
        for (const [key, vals] of [...notEqualsMap.entries()].sort()) {
          parts.push(vals.length === 1 ? `${key}!=${vals[0]}` : `${key} notin (${[...vals].sort().join(',')})`)
        }
        for (const k of existsKeys.sort()) parts.push(k)
        for (const k of notExistsKeys.sort()) parts.push(`!${k}`)
        return parts.join(',')
      }

      const reSerialized = reSerialize(parsed)
      expect(reSerialized).toBe(selectorString)
    })
  })
})
