<!--
  MarkdownLite — renders the release-notes Markdown subset (see lib/markdownLite.ts)
  as plain Vue nodes. No v-html: text comes through {{ }} / h(tag, string) and is
  escaped by construction, so there is no untrusted-HTML surface even though the
  source is a GitHub release body. Inline segments render via one functional
  component (Inline) reused across headings, paragraphs and list items.
-->
<script setup lang="ts">
import { computed, h, type VNode } from 'vue'
import { parseMarkdownLite, type MdInline } from '@/lib/markdownLite'

const props = defineProps<{ source: string }>()
const blocks = computed(() => parseMarkdownLite(props.source))

// Inline renderer — maps segments to escaped nodes (plain strings for text).
const Inline = (p: { segs: MdInline[] }): (VNode | string)[] =>
  p.segs.map((s, i) => {
    switch (s.type) {
      case 'strong':
        return h('strong', { key: i, class: 'font-semibold text-foreground' }, s.value)
      case 'em':
        return h('em', { key: i }, s.value)
      case 'code':
        return h(
          'code',
          { key: i, class: 'rounded bg-muted px-1 py-0.5 font-mono text-[0.85em]' },
          s.value,
        )
      case 'link':
        return h(
          'a',
          {
            key: i,
            href: s.href,
            target: '_blank',
            rel: 'noopener noreferrer',
            class: 'text-primary underline underline-offset-2 hover:no-underline',
          },
          s.value,
        )
      default:
        return s.value
    }
  })
</script>

<template>
  <div class="space-y-3 text-sm leading-relaxed text-foreground">
    <template v-for="(b, bi) in blocks" :key="bi">
      <component
        :is="b.level >= 3 ? 'h4' : 'h3'"
        v-if="b.type === 'heading'"
        class="font-semibold text-foreground"
        :class="b.level >= 3 ? 'text-sm mt-1' : 'text-base'"
      >
        <Inline :segs="b.text" />
      </component>

      <p v-else-if="b.type === 'paragraph'">
        <Inline :segs="b.text" />
      </p>

      <ul v-else-if="b.type === 'list'" class="list-disc space-y-1.5 pl-5">
        <li v-for="(item, li) in b.items" :key="li">
          <Inline :segs="item" />
        </li>
      </ul>
    </template>
  </div>
</template>
