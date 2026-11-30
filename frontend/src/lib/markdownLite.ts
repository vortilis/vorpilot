/**
 * markdownLite.ts — tiny, safe Markdown parser for the subset our release notes
 * use (headings, `-`/`*` bullet lists, **bold**, *italic*, `code`, links).
 *
 * Scope: release notes are our own CHANGELOG sections, so this deliberately does
 * NOT implement full CommonMark — just enough to render them cleanly. It returns
 * a structured block/inline tree; the renderer emits plain Vue nodes (no v-html),
 * so every text value is escaped by construction and there is no untrusted-HTML
 * surface.
 *
 * Two behaviours that matter for the What's New dialog:
 *  - Paragraph and list-item lines are JOINED with spaces (a single newline is a
 *    soft break per Markdown), so the CHANGELOG's ~80-column hard wrapping does
 *    not leak through as ragged mid-sentence line breaks.
 *  - Link hrefs are scheme-checked (http/https/mailto only); anything else is
 *    rendered as literal text.
 */

export type MdInline =
  | { type: 'text'; value: string }
  | { type: 'strong'; value: string }
  | { type: 'em'; value: string }
  | { type: 'code'; value: string }
  | { type: 'link'; value: string; href: string }

export type MdBlock =
  | { type: 'heading'; level: number; text: MdInline[] }
  | { type: 'paragraph'; text: MdInline[] }
  | { type: 'list'; items: MdInline[][] }

/** Allow only safe schemes; return null for anything we won't turn into an <a>. */
function safeHref(url: string): string | null {
  const u = url.trim()
  return /^https?:\/\//i.test(u) || /^mailto:/i.test(u) ? u : null
}

/**
 * Split a single line of text into inline segments. Precedence (first-match wins
 * per position): `code` → **strong** → [link](url) → *em*. Bold/italic content is
 * treated as plain (no nesting) — sufficient for changelog prose.
 */
export function parseInline(text: string): MdInline[] {
  const out: MdInline[] = []
  // Order in the alternation encodes precedence at each scan position.
  const re = /`([^`]+)`|\*\*([^*]+)\*\*|\[([^\]]+)\]\(([^)\s]+)\)|\*([^*\n]+)\*/g
  let last = 0
  let m: RegExpExecArray | null
  while ((m = re.exec(text)) !== null) {
    if (m.index > last) out.push({ type: 'text', value: text.slice(last, m.index) })
    if (m[1] !== undefined) {
      out.push({ type: 'code', value: m[1] })
    } else if (m[2] !== undefined) {
      out.push({ type: 'strong', value: m[2] })
    } else if (m[3] !== undefined) {
      const href = safeHref(m[4])
      // Unknown/unsafe scheme → keep the original literal text, never emit the link.
      out.push(href ? { type: 'link', value: m[3], href } : { type: 'text', value: m[0] })
    } else if (m[5] !== undefined) {
      out.push({ type: 'em', value: m[5] })
    }
    last = m.index + m[0].length
  }
  if (last < text.length) out.push({ type: 'text', value: text.slice(last) })
  return out.length ? out : [{ type: 'text', value: text }]
}

const isBullet = (l: string) => /^\s*[-*]\s+/.test(l)
const isHeading = (l: string) => /^#{1,6}\s+/.test(l)

/** Parse a Markdown release-notes string into a flat block list. */
export function parseMarkdownLite(md: string): MdBlock[] {
  const lines = (md ?? '').replace(/\r\n?/g, '\n').split('\n')
  const n = lines.length
  const blocks: MdBlock[] = []
  let i = 0

  while (i < n) {
    const line = lines[i]

    if (line.trim() === '') { i++; continue }

    // Heading — "# " … "###### "
    const h = /^(#{1,6})\s+(.*)$/.exec(line)
    if (h) {
      blocks.push({ type: 'heading', level: h[1].length, text: parseInline(h[2].trim()) })
      i++
      continue
    }

    // Bullet list — items may span multiple wrapped/indented lines, and items may
    // be separated by a blank line (still one list).
    if (isBullet(line)) {
      const items: string[] = []
      while (i < n) {
        const cur = lines[i]
        if (isBullet(cur)) {
          items.push(cur.replace(/^\s*[-*]\s+/, '').trim())
          i++
        } else if (cur.trim() === '') {
          // Blank line: keep the list open only if the next non-blank is a bullet.
          let j = i + 1
          while (j < n && lines[j].trim() === '') j++
          if (j < n && isBullet(lines[j])) { i = j; continue }
          break
        } else if (/^\s+\S/.test(cur) && items.length) {
          // Indented continuation of the current item — soft-join with a space.
          items[items.length - 1] += ' ' + cur.trim()
          i++
        } else {
          break
        }
      }
      blocks.push({ type: 'list', items: items.map(parseInline) })
      continue
    }

    // Paragraph — join consecutive non-blank lines until a blank/bullet/heading.
    const para: string[] = [line.trim()]
    i++
    while (i < n && lines[i].trim() !== '' && !isBullet(lines[i]) && !isHeading(lines[i])) {
      para.push(lines[i].trim())
      i++
    }
    blocks.push({ type: 'paragraph', text: parseInline(para.join(' ')) })
  }

  return blocks
}
