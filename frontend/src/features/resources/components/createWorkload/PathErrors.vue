<script setup lang="ts">
/**
 * PathErrors — the errors that landed on these exact paths of the form's
 * object and that no field shows: a list ("Required value" on env), a row of
 * it (env[1]: "may not have more than one source"), a container, an anchor of
 * Other fields (a field not on screen, named in the message). Fields show
 * their own errors (DocField).
 */
import { computed, inject } from 'vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { toFieldPath, type Path } from '../../createForm/objectPath'

const props = defineProps<{ paths: readonly Path[] }>()

const { doc } = inject(FORM_DOC)!
const messages = computed(() =>
  props.paths.map(path => doc.errors[toFieldPath(path)]).filter((message): message is string => Boolean(message)))
</script>

<template>
  <p v-for="(message, index) in messages" :key="index" class="text-xs text-destructive" data-testid="path-error">
    {{ message }}
  </p>
</template>
