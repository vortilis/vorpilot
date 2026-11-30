/**
 * markdownLite.test.ts — unit tests for the release-notes Markdown subset parser.
 *
 * Focus: the two behaviours the What's New dialog depends on — Markdown structure
 * (headings/bold/code/lists) and soft-joining of hard-wrapped lines — plus link
 * scheme safety.
 */
import { describe, test, expect } from 'vitest'
import { parseInline, parseMarkdownLite } from '../markdownLite'

describe('parseInline', () => {
  test('plain text → single text segment', () => {
    expect(parseInline('hello world')).toEqual([{ type: 'text', value: 'hello world' }])
  })

  test('**bold** in the middle', () => {
    expect(parseInline('a **b** c')).toEqual([
      { type: 'text', value: 'a ' },
      { type: 'strong', value: 'b' },
      { type: 'text', value: ' c' },
    ])
  })

  test('`code` span', () => {
    expect(parseInline('run `npm test` now')).toEqual([
      { type: 'text', value: 'run ' },
      { type: 'code', value: 'npm test' },
      { type: 'text', value: ' now' },
    ])
  })

  test('*italic*', () => {
    expect(parseInline('an *emphasised* word')).toEqual([
      { type: 'text', value: 'an ' },
      { type: 'em', value: 'emphasised' },
      { type: 'text', value: ' word' },
    ])
  })

  test('safe http link → link segment', () => {
    expect(parseInline('see [docs](https://example.com/x)')).toEqual([
      { type: 'text', value: 'see ' },
      { type: 'link', value: 'docs', href: 'https://example.com/x' },
    ])
  })

  test('unsafe scheme link → literal text (never emitted as <a>)', () => {
    // javascript: URLs must not become a link segment. Reconstructed text must
    // equal the original — regardless of how many text segments it splits into.
    const src = '[x](javascript:alert(1))'
    const segs = parseInline(src)
    expect(segs.every((s) => s.type === 'text')).toBe(true)
    expect(segs.map((s) => (s as { value: string }).value).join('')).toBe(src)
  })
})

describe('parseMarkdownLite — structure', () => {
  test('heading level is captured', () => {
    const blocks = parseMarkdownLite('### Fixed')
    expect(blocks).toEqual([
      { type: 'heading', level: 3, text: [{ type: 'text', value: 'Fixed' }] },
    ])
  })

  test('bullet list with inline bold', () => {
    const blocks = parseMarkdownLite('- **Title.** body')
    expect(blocks).toEqual([
      {
        type: 'list',
        items: [
          [
            { type: 'strong', value: 'Title.' },
            { type: 'text', value: ' body' },
          ],
        ],
      },
    ])
  })

  test('multiple bullets separated by a blank line stay one list', () => {
    const blocks = parseMarkdownLite('- one\n\n- two')
    expect(blocks).toHaveLength(1)
    expect(blocks[0]).toMatchObject({ type: 'list' })
    expect((blocks[0] as { items: unknown[] }).items).toHaveLength(2)
  })
})

describe('parseMarkdownLite — soft-join of hard-wrapped lines', () => {
  test('wrapped paragraph lines join with single spaces (no ragged breaks)', () => {
    const md = 'The RAM gauge sometimes reported\nRequests many times higher than\nCapacity.'
    const blocks = parseMarkdownLite(md)
    expect(blocks).toEqual([
      {
        type: 'paragraph',
        text: [
          { type: 'text', value: 'The RAM gauge sometimes reported Requests many times higher than Capacity.' },
        ],
      },
    ])
  })

  test('indented list-item continuation lines soft-join into the item', () => {
    // Mirrors the CHANGELOG shape: bullet + 2-space-indented continuation lines.
    const md = [
      '### Fixed',
      '',
      '- **Cluster Health could show a huge Requests total.** The RAM gauge',
      '  sometimes reported Requests many times higher than Capacity — memory',
      '  values were interpreted with the wrong unit.',
    ].join('\n')

    const blocks = parseMarkdownLite(md)
    expect(blocks[0]).toMatchObject({ type: 'heading', level: 3 })
    const list = blocks[1] as { type: 'list'; items: { type: string; value: string }[][] }
    expect(list.type).toBe('list')
    expect(list.items).toHaveLength(1)
    // Reconstruct the item's plain text; must be one clean sentence, no newlines.
    const text = list.items[0].map((s) => s.value).join('')
    expect(text).not.toContain('\n')
    expect(text).toContain('The RAM gauge sometimes reported Requests many times higher than Capacity — memory values were interpreted with the wrong unit.')
    expect(list.items[0][0]).toEqual({ type: 'strong', value: 'Cluster Health could show a huge Requests total.' })
  })
})
