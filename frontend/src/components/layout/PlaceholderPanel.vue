/**
 * PlaceholderPanel - Fallback panel for unknown or unimplemented tab types.
 *
 * Used when:
 * - Tab type is not yet implemented (shell, files, etc.)
 * - Tab has no resourceRef (guard for logs/yaml)
 */
<template>
  <div class="h-full flex items-center justify-center text-muted-foreground text-sm">
    <div class="text-center">
      <component :is="icon" class="size-8 mx-auto mb-2 opacity-50" />
      <p>{{ resource?.name || 'Unknown' }}</p>
      <p class="text-xs mt-1">Content placeholder</p>
    </div>
  </div>
</template>

<script setup lang="ts">
import { FileText } from 'lucide-vue-next'
import type { ResourceRef } from '@/stores/bottomPanelStore'

defineProps<{
  resource?: ResourceRef
}>()

const icon = FileText
</script>
