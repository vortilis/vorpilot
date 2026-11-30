<script setup lang="ts">
/**
 * ReadOnlyDiff — a read-only Monaco diff of two texts side by side (the
 * compare page). The models are owned here and disposed with the editor:
 * Monaco's editor dispose() leaves the models alive (as useMonacoEditor notes).
 * New texts replace the model contents in place, so the scroll position and
 * the split stay. The theme follows the app's.
 */
import { onMounted, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { monaco } from '@/lib/monacoWorker'
import { monacoThemeMap, registerMonacoThemes } from '@/lib/monacoThemes'
import { useThemeStore } from '@/stores/themeStore'

const props = withDefaults(defineProps<{
  original: string
  modified: string
  language?: string
}>(), { language: 'yaml' })

const themeStore = useThemeStore()
registerMonacoThemes()

const container = ref<HTMLElement | null>(null)
const editor = shallowRef<monaco.editor.IStandaloneDiffEditor | null>(null)
let models: monaco.editor.ITextModel[] = []

onMounted(() => {
  if (!container.value) return
  editor.value = monaco.editor.createDiffEditor(container.value, {
    readOnly: true,
    originalEditable: false,
    // Keeps the textarea for the keyboard layers (see useMonacoEditor).
    editContext: false,
    renderSideBySide: true,
    enableSplitViewResizing: true,
    automaticLayout: true,
    minimap: { enabled: false },
    scrollBeyondLastLine: false,
    fontSize: 13,
    theme: monacoThemeMap[themeStore.theme] || 'vs-dark',
  })
  models = [
    monaco.editor.createModel(props.original, props.language),
    monaco.editor.createModel(props.modified, props.language),
  ]
  editor.value.setModel({ original: models[0], modified: models[1] })
})

watch(() => props.original, (text) => { if (models[0] && models[0].getValue() !== text) models[0].setValue(text) })
watch(() => props.modified, (text) => { if (models[1] && models[1].getValue() !== text) models[1].setValue(text) })
watch(() => themeStore.theme, (theme) => { monaco.editor.setTheme(monacoThemeMap[theme] || 'vs-dark') })

onBeforeUnmount(() => {
  editor.value?.dispose()
  editor.value = null
  for (const model of models) model.dispose()
  models = []
})
</script>

<template>
  <div ref="container" class="h-full w-full" data-testid="read-only-diff" />
</template>
