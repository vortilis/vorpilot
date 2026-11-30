<script setup lang="ts">
/**
 * LabelColumnsSection - Settings section for label-to-column mappings
 *
 * Allows users to configure which Kubernetes labels appear as
 * dedicated columns in resource tables. Per-resource-type configuration.
 * Uses labelMappingsStore for persistence.
 */
import { ref, computed } from 'vue'
import { useLabelMappingsStore } from '@/stores/labelMappingsStore'
import { useNavigation } from '@/composables/useNavigation'
import { Input } from '@/components/ui/input'
import { Button } from '@/components/ui/button'
import { Plus, X } from 'lucide-vue-next'

const labelStore = useLabelMappingsStore()
const { allItems } = useNavigation()

// Resource type suggestions from cluster discovery (deduplicated by name)
const resourceTypeSuggestions = computed(() => {
  const seen = new Set<string>()
  return allItems.value
    .filter(item => {
      if (seen.has(item.name)) return false
      seen.add(item.name)
      return true
    })
    .map(item => item.name)
    .sort()
})

// New mapping form state
const newResourceType = ref('')
const newLabelKey = ref('')
const newHeader = ref('')

// All configured types for display
const configuredTypes = computed(() => labelStore.getConfiguredTypes())

// Validation: all fields required, no duplicate (normalize type for consistent check)
const canAdd = computed(() => {
  const rt = newResourceType.value.trim().toLowerCase()
  const lk = newLabelKey.value.trim()
  const hd = newHeader.value.trim()
  if (!rt || !lk || !hd) return false
  const existing = labelStore.getMappings(rt)
  return !existing.some(m => m.labelKey === lk)
})

function handleAdd(): void {
  if (!canAdd.value) return
  labelStore.addMapping(newResourceType.value.trim(), {
    labelKey: newLabelKey.value.trim(),
    header: newHeader.value.trim(),
  })
  // Clear inputs (keep resource type for batch adds)
  newLabelKey.value = ''
  newHeader.value = ''
}

function handleRemove(resourceType: string, labelKey: string): void {
  labelStore.removeMapping(resourceType, labelKey)
}
</script>

<template>
  <div class="space-y-4">
    <!-- Add new mapping -->
    <div class="space-y-3">
      <div class="grid grid-cols-3 gap-2">
        <div class="relative">
          <Input
            v-model="newResourceType"
            placeholder="Resource type (e.g. pods)"
            class="font-mono text-sm"
            list="resource-type-suggestions"
          />
          <datalist id="resource-type-suggestions">
            <option v-for="rt in resourceTypeSuggestions" :key="rt" :value="rt" />
          </datalist>
        </div>
        <Input
          v-model="newLabelKey"
          placeholder="Label key (e.g. app)"
          class="font-mono text-sm"
          @keyup.enter="handleAdd"
        />
        <div class="flex gap-2">
          <Input
            v-model="newHeader"
            placeholder="Column header"
            class="text-sm"
            @keyup.enter="handleAdd"
          />
          <Button
            variant="outline"
            size="sm"
            :disabled="!canAdd"
            @click="handleAdd"
          >
            <Plus class="size-4" />
          </Button>
        </div>
      </div>
    </div>

    <!-- Configured mappings by resource type -->
    <div v-if="configuredTypes.length > 0" class="space-y-3">
      <div
        v-for="rt in configuredTypes"
        :key="rt"
        class="space-y-1"
      >
        <p class="text-sm font-medium text-muted-foreground">{{ rt }}</p>
        <div
          v-for="mapping in labelStore.getMappings(rt)"
          :key="mapping.labelKey"
          class="flex items-center gap-2 rounded-xs bg-muted/50 px-3 py-1.5 text-sm"
        >
          <span class="font-mono text-muted-foreground">{{ mapping.labelKey }}</span>
          <span class="text-muted-foreground">&rarr;</span>
          <span>{{ mapping.header }}</span>
          <button
            type="button"
            class="ml-auto text-muted-foreground hover:text-destructive"
            @click="handleRemove(rt, mapping.labelKey)"
          >
            <X class="size-3.5" />
          </button>
        </div>
      </div>
    </div>

    <p v-else class="text-sm text-muted-foreground">
      No label columns configured. Add a mapping above to show label values as table columns.
    </p>
  </div>
</template>
