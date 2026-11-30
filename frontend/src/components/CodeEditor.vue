<script setup lang="ts">
/**
 * CodeEditor — an editable Monaco editor of one text (YAML by default), bound
 * with v-model: the editable sibling of ReadOnlyCode, for texts that are not
 * cluster resources (YamlEditor is tied to a resource: saving, sessions,
 * deploy). The model is owned here and disposed with the editor. The theme
 * follows the app's.
 */
import { onMounted, onBeforeUnmount, ref, shallowRef, watch } from 'vue'
import { monaco } from '@/lib/monacoWorker'
import { monacoThemeMap, registerMonacoThemes } from '@/lib/monacoThemes'
import { useThemeStore } from '@/stores/themeStore'

const props = withDefaults(defineProps<{ language?: string; readOnly?: boolean }>(), { language: 'yaml', readOnly: false })
const text = defineModel<string>({ required: true })

const themeStore = useThemeStore()
registerMonacoThemes()

const container = ref<HTMLElement | null>(null)
const editor = shallowRef<monaco.editor.IStandaloneCodeEditor | null>(null)
let model: monaco.editor.ITextModel | null = null

onMounted(() => {
  if (!container.value) return
  model = monaco.editor.createModel(text.value, props.language)
  model.onDidChangeContent(() => {
    const value = model?.getValue() ?? ''
    if (value !== text.value) text.value = value
  })
  editor.value = monaco.editor.create(container.value, {
    model,
    readOnly: props.readOnly,
    // Keeps the textarea for the keyboard layers (see useMonacoEditor).
    editContext: false,
    automaticLayout: true,
    minimap: { enabled: false },
    scrollBeyondLastLine: false,
    tabSize: 2,
    fontSize: 13,
    theme: monacoThemeMap[themeStore.theme] || 'vs-dark',
  })
})

watch(text, value => { if (model && model.getValue() !== value) model.setValue(value) })
watch(() => props.readOnly, readOnly => editor.value?.updateOptions({ readOnly }))
watch(() => themeStore.theme, theme => { monaco.editor.setTheme(monacoThemeMap[theme] || 'vs-dark') })

onBeforeUnmount(() => {
  editor.value?.dispose()
  editor.value = null
  model?.dispose()
  model = null
})
</script>

<template>
  <div ref="container" class="h-full w-full" />
</template>
