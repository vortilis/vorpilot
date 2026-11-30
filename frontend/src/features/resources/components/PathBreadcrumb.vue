<!-- PathBreadcrumb.vue - Clickable path breadcrumb for navigation -->
<script setup lang="ts">
import { computed } from 'vue'
import { ChevronRight, Home } from 'lucide-vue-next'

const props = defineProps<{
  path: string
}>()

const emit = defineEmits<{
  (e: 'navigate', path: string): void
}>()

interface BreadcrumbPart {
  name: string
  path: string
}

const parts = computed<BreadcrumbPart[]>(() => {
  const segments = props.path.split('/').filter(Boolean)
  const result: BreadcrumbPart[] = []
  let currentPath = ''

  for (const segment of segments) {
    currentPath += '/' + segment
    result.push({ name: segment, path: currentPath })
  }

  return result
})
</script>

<template>
  <div class="breadcrumb flex items-center gap-1 text-sm">
    <!-- Root -->
    <button
      class="flex items-center gap-1 px-2 py-1 rounded hover:bg-muted"
      @click="emit('navigate', '/')"
    >
      <Home class="h-4 w-4" />
    </button>

    <!-- Parts -->
    <template v-for="(part, index) in parts" :key="part.path">
      <ChevronRight class="h-4 w-4 text-muted-foreground" />
      <button
        class="px-2 py-1 rounded hover:bg-muted"
        :class="{ 'text-foreground font-medium': index === parts.length - 1 }"
        @click="emit('navigate', part.path)"
      >
        {{ part.name }}
      </button>
    </template>
  </div>
</template>
