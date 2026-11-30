/**
 * MarkdownLite.test.ts — renders the actual release-notes shape end-to-end and
 * asserts the What's New complaint is fixed: Markdown formats (heading/bold/list)
 * and hard-wrapped lines no longer leak raw markers or ragged mid-sentence breaks.
 */
import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import MarkdownLite from '../MarkdownLite.vue'

// The 0.4.0 CHANGELOG section body, exactly as it arrives (hard-wrapped ~80 col).
const NOTES = [
  '### Fixed',
  '',
  "- **Cluster Health could show an impossibly large memory Requests total.** The",
  "  RAM gauge on the Cluster Health dashboard sometimes reported Requests many",
  "  times higher than the cluster's real memory Capacity — for example terabytes",
  '  of requests on a cluster with only hundreds of gigabytes of memory. Certain',
  "  memory values were interpreted with the wrong unit, so a single node's requests",
  '  could be overstated by roughly a thousandfold and inflate the whole-cluster',
  '  total far beyond anything a cluster could actually request. Memory (and CPU)',
  '  Requests now reflect reality.',
].join('\n')

describe('MarkdownLite render', () => {
  test('renders structural Markdown, not raw markers', () => {
    const w = mount(MarkdownLite, { props: { source: NOTES } })

    // Heading rendered as an element (not literal "###").
    const heading = w.find('h3, h4')
    expect(heading.exists()).toBe(true)
    expect(heading.text()).toBe('Fixed')

    // Bullet rendered as a real list item with a bold lead.
    expect(w.find('ul li').exists()).toBe(true)
    expect(w.find('strong').text()).toBe(
      'Cluster Health could show an impossibly large memory Requests total.',
    )

    // No raw Markdown markers survive into the text.
    const text = w.text()
    expect(text).not.toContain('###')
    expect(text).not.toContain('**')
    expect(text).not.toMatch(/(^|\s)- /) // no leading "- " bullet marker

    // Hard-wrapped lines are soft-joined — the sentence is contiguous.
    expect(text).toContain(
      "times higher than the cluster's real memory Capacity — for example terabytes of requests",
    )
    expect(text).toContain('Requests now reflect reality.')
  })

  test('empty source renders nothing', () => {
    const w = mount(MarkdownLite, { props: { source: '' } })
    expect(w.text()).toBe('')
  })

  test('links only emit for safe schemes', () => {
    const w = mount(MarkdownLite, {
      props: { source: 'ok [site](https://example.com) bad [x](javascript:alert(1))' },
    })
    const links = w.findAll('a')
    expect(links).toHaveLength(1)
    expect(links[0].attributes('href')).toBe('https://example.com')
    expect(links[0].attributes('rel')).toBe('noopener noreferrer')
    // The unsafe one stays as literal text.
    expect(w.text()).toContain('javascript:alert(1)')
  })
})
