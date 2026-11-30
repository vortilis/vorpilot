<!-- ContainerSelectDialog.vue - Dialog for selecting container before opening file browser -->
<script setup lang="ts">
import { ref, watch, computed, useId, onUnmounted } from 'vue'
import { Dialog, DialogContent, DialogDescription, DialogHeader, DialogTitle, DialogFooter } from '@/components/ui/dialog'
import { Button } from '@/components/ui/button'
import { RadioGroup, RadioGroupItem } from '@/components/ui/radio-group'
import { Label } from '@/components/ui/label'
import { useDialogKeyboard } from '@/composables/keyboard/useDialogKeyboard'
import { useActionDialogsStore } from '@/stores/actionDialogsStore'
import { Box } from 'lucide-vue-next'
import { KeyboardHint } from '@/components/ui/kbd'

const props = defineProps<{
  open: boolean
  containers: Array<{ name: string; isInit?: boolean }>
  podName: string
}>()

const emit = defineEmits<{
  'update:open': [value: boolean]
  select: [container: string]
  cancel: []
}>()

const selectedContainer = ref(props.containers[0]?.name || '')

// Reset selection when dialog opens
watch(() => props.open, (newOpen) => {
  if (newOpen && props.containers.length > 0) {
    selectedContainer.value = props.containers[0].name
  }
})

function handleSelect() {
  if (selectedContainer.value) {
    emit('select', selectedContainer.value)
    emit('update:open', false)
  }
}

function handleCancel() {
  emit('cancel')
  emit('update:open', false)
}

// ─────────────────────────────────────────────────────────────────────────────
// Keyboard Integration
// ─────────────────────────────────────────────────────────────────────────────

const store = useActionDialogsStore()
const dialogId = `container-select-${useId()}`

watch(() => props.open, (open) => {
  if (open) {
    store.pushDialog(dialogId)
  } else {
    store.popDialog(dialogId)
  }
}, { immediate: true })

onUnmounted(() => {
  store.popDialog(dialogId)
})

const { dialogRef } = useDialogKeyboard({
  open: computed(() => props.open),
  onCancel: handleCancel,
  onConfirm: () => {
    if (selectedContainer.value) {
      handleSelect()
    }
  },
  depth: computed(() => store.getDialogDepth(dialogId)),
})
</script>

<template>
  <Dialog :open="open" @update:open="emit('update:open', $event)">
    <DialogContent ref="dialogRef" class="max-w-sm">
      <DialogHeader class="pb-3 border-b border-border">
        <DialogTitle class="flex items-center gap-2 font-medium">
          <Box class="size-5" />
          Select Container
        </DialogTitle>
      </DialogHeader>

      <DialogDescription class="pt-1">
        Choose container in <span class="font-medium text-foreground">{{ podName }}</span>
      </DialogDescription>

      <div class="py-4">
        <RadioGroup v-model="selectedContainer" class="space-y-2">
          <div
            v-for="container in containers"
            :key="container.name"
            class="flex items-center space-x-2"
          >
            <RadioGroupItem :value="container.name" :id="container.name" />
            <Label :for="container.name" class="flex items-center gap-2">
              {{ container.name }}
              <span v-if="container.isInit" class="text-xs text-muted-foreground">(init)</span>
            </Label>
          </div>
        </RadioGroup>
      </div>

      <DialogFooter>
        <Button variant="outline" tabindex="-1" @click="handleCancel">
          Cancel
          <KeyboardHint>Esc</KeyboardHint>
        </Button>
        <Button tabindex="-1" :disabled="!selectedContainer" @click="handleSelect">
          Open
          <KeyboardHint>Enter</KeyboardHint>
        </Button>
      </DialogFooter>
    </DialogContent>
  </Dialog>
</template>
