<script setup lang="ts">
/**
 * WhatsNewItems — the body of What's new, shared by the dialog after an
 * update and Settings → About: notices in the warning tone, highlights with
 * their icon, shortcut and "Open …" link, then the "also" lines. With
 * `versions` each row names its release (a digest over several); Settings
 * lists one release at a time and leaves them out.
 */
import { computed } from 'vue'
import { ArrowRight, Check } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'
import { itemView } from './itemView'
import type { ReleaseItem } from './releases'

type Item = ReleaseItem & { version?: string }

const props = withDefaults(defineProps<{
  items: readonly Item[]
  also: readonly { text: string; version?: string }[]
  /** Lines of "also" left out, told as "and N more". */
  moreCount?: number
  /** Name the release on every row. */
  versions?: boolean
  /** Heading of the "also" lines. */
  alsoTitle?: string
}>(), { moreCount: 0, versions: false, alsoTitle: 'Also in these releases' })

const emit = defineEmits<{ go: [item: Item] }>()

const rows = computed(() => props.items.map(item => ({ item, view: itemView(item) })))
</script>

<template>
  <div>
    <ul v-if="rows.length" class="space-y-1">
      <li
        v-for="{ item, view } in rows" :key="`${item.version ?? ''}:${item.title}`"
        class="grid grid-cols-[2.25rem_1fr] gap-3 rounded-lg p-2"
        :class="item.notice ? 'border border-status-warning/45 bg-status-warning/8' : 'hover:bg-muted/45'"
        :data-testid="item.notice ? 'whats-new-notice' : 'whats-new-item'"
      >
        <div
          class="flex size-9 items-center justify-center rounded-lg"
          :class="item.notice ? 'bg-status-warning/18 text-status-warning' : 'bg-muted'"
        >
          <component :is="view.icon" class="size-[18px]" />
        </div>
        <div class="min-w-0">
          <div class="flex items-baseline gap-2 text-sm font-medium">
            <span><span v-if="item.notice" class="sr-only">Important: </span>{{ item.title }}</span>
            <span v-if="versions && item.version" class="ml-auto shrink-0 font-mono text-xs font-normal text-muted-foreground">{{ item.version }}</span>
          </div>
          <p class="mt-0.5 text-[13px] leading-relaxed text-muted-foreground">
            {{ item.text }}
            <KeyboardHint v-if="view.shortcut" class="ml-1">{{ view.shortcut }}</KeyboardHint>
          </p>
          <button
            v-if="view.link" type="button"
            class="mt-1.5 inline-flex items-center gap-1 text-[13px] underline-offset-4 hover:underline"
            data-testid="whats-new-go"
            @click="emit('go', item)"
          >
            {{ view.link }} <ArrowRight class="size-3.5" />
          </button>
        </div>
      </li>
    </ul>

    <template v-if="also.length">
      <h3 class="mx-2 mt-4 mb-2 text-[11px] font-medium uppercase tracking-wider text-muted-foreground">{{ alsoTitle }}</h3>
      <ul class="space-y-1.5 px-2" data-testid="whats-new-also">
        <li v-for="line in also" :key="`${line.version ?? ''}:${line.text}`" class="grid grid-cols-[1rem_1fr_auto] gap-2 text-[13px] leading-snug">
          <Check class="mt-0.5 size-3.5 text-muted-foreground" />
          <span>{{ line.text }}</span>
          <span v-if="versions && line.version" class="font-mono text-xs text-muted-foreground">{{ line.version }}</span>
        </li>
        <li v-if="moreCount" class="pl-6 text-[13px] text-muted-foreground">
          and {{ moreCount }} more in the full changelog
        </li>
      </ul>
    </template>
  </div>
</template>
