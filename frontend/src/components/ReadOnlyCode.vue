<script setup lang="ts">
/**
 * ReadOnlyCode — a read-only Monaco view of one text (YAML by default), the
 * single-editor sibling of ReadOnlyDiff: values, manifests. CodeEditor in its
 * read-only mode, which owns and disposes the model; a new text replaces the
 * model contents in place.
 */
import CodeEditor from './CodeEditor.vue'

withDefaults(defineProps<{
  text: string
  language?: string
}>(), { language: 'yaml' })
</script>

<template>
  <CodeEditor :model-value="text" :language="language" read-only />
</template>
