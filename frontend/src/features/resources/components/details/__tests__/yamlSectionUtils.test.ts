/**
 * Tests for YamlSection utility logic
 *
 * Tests YAML conversion and highlight.js integration
 * used in YamlSection.vue. Pure functions tested in isolation.
 */
import { describe, test, expect } from 'vitest'
import { stringify } from 'yaml'
import hljs from 'highlight.js/lib/core'
import yamlLang from 'highlight.js/lib/languages/yaml'

// Register once at module level (same pattern as YamlSection.vue)
hljs.registerLanguage('yaml', yamlLang)

// Utility functions (mirror YamlSection.vue logic)
function toYamlString(data: Record<string, unknown> | undefined): string {
  if (!data) return ''
  return stringify(data).trimEnd()
}

function highlightYaml(code: string): string {
  if (!code) return ''
  return hljs.highlight(code, { language: 'yaml' }).value
}

describe('YamlSection utilities', () => {
  describe('toYamlString', () => {
    test('returns empty string for undefined', () => {
      expect(toYamlString(undefined)).toBe('')
    })

    test('converts flat object to YAML', () => {
      const result = toYamlString({ replicas: 3, name: 'test' })
      expect(result).toContain('replicas: 3')
      expect(result).toContain('name: test')
    })

    test('converts nested object to YAML', () => {
      const result = toYamlString({
        containers: [{ name: 'nginx', image: 'nginx:latest' }],
      })
      expect(result).toContain('containers:')
      expect(result).toContain('- name: nginx')
      expect(result).toContain('  image: nginx:latest')
    })

    test('handles booleans and null', () => {
      const result = toYamlString({ enabled: true, value: null })
      expect(result).toContain('true')
      expect(result).toContain('null')
    })

    test('handles empty object', () => {
      expect(toYamlString({})).toBe('{}')
    })
  })

  describe('highlightYaml', () => {
    test('returns empty string for empty input', () => {
      expect(highlightYaml('')).toBe('')
    })

    test('produces hljs-attr for keys', () => {
      const result = highlightYaml('replicas: 3\n')
      expect(result).toContain('hljs-attr')
    })

    test('produces hljs-number for numbers', () => {
      const result = highlightYaml('replicas: 3\n')
      expect(result).toContain('hljs-number')
    })

    test('produces hljs-string for quoted strings', () => {
      const result = highlightYaml('image: "nginx:latest"\n')
      expect(result).toContain('hljs-string')
    })

    test('produces hljs-literal for booleans', () => {
      const result = highlightYaml('enabled: true\n')
      expect(result).toContain('hljs-literal')
    })

    test('produces balanced HTML tags', () => {
      const yaml = toYamlString({ spec: { replicas: 3, image: 'nginx' } })
      const html = highlightYaml(yaml)
      const opens = (html.match(/<span/g) ?? []).length
      const closes = (html.match(/<\/span>/g) ?? []).length
      expect(opens).toBe(closes)
    })
  })
})
