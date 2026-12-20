<script setup lang="ts">
/**
 * IngressTlsEditor — the TLS entries of an Ingress: the hosts a certificate
 * covers and the Secret holding it (picked from the namespace's TLS Secrets).
 * A host no rule serves is pointed out: the certificate would cover a host
 * nothing routes. Fields edit the form's object (FORM_DOC).
 */
import { computed, inject } from 'vue'
import { Plus, X } from 'lucide-vue-next'
import { Button } from '@/components/ui/button'
import DocField from '../createForm/DocField.vue'
import ObjectPicker from '../createWorkload/ObjectPicker.vue'
import PathErrors from '../createWorkload/PathErrors.vue'
import { FORM_DOC } from '../../createForm/formDocContext'
import { addElement, removeElement } from '../../createForm/formDoc'
import { getAt } from '../../createForm/objectPath'
import { itemId } from '../../createForm/itemIds'
import { tlsHostsOutsideRules } from '../../createForm/ingressKinds'
import type { PickerList } from '../../composables/usePickerList'

const props = defineProps<{ secrets: PickerList }>()

const { doc } = inject(FORM_DOC)!
const TLS = ['spec', 'tls'] as const

const entries = computed(() => {
  const items = getAt(doc.object, TLS)
  return Array.isArray(items) ? items.map((item, index) => ({ key: itemId(item as object), index })) : []
})
const outside = computed(() => tlsHostsOutsideRules(doc.object))
</script>

<template>
  <section class="flex flex-col gap-3">
    <h2 class="text-sm font-medium">TLS</h2>
    <PathErrors :paths="[[...TLS]]" />
    <div v-for="entry in entries" :key="entry.key" class="flex items-start gap-2 rounded-md border p-3" data-testid="ingress-tls">
      <div class="grid flex-1 grid-cols-2 gap-2">
        <DocField :path="[...TLS, entry.index, 'hosts']" label="Hosts" kind="list" mono placeholder="app.example.com" />
        <ObjectPicker
          :path="[...TLS, entry.index, 'secretName']" label="Certificate Secret" :picker="props.secrets"
          hint="A Secret of type kubernetes.io/tls"
        />
        <PathErrors :paths="[[...TLS, entry.index]]" />
      </div>
      <Button
        variant="ghost" size="icon" class="mt-6 size-8 shrink-0" :aria-label="`Remove TLS entry ${entry.index + 1}`"
        @click="removeElement(doc, [...TLS], entry.index)"
      >
        <X class="size-4" />
      </Button>
    </div>
    <p v-if="outside.length > 0" class="text-xs text-status-warning" data-testid="ingress-tls-outside">
      No rule serves {{ outside.join(', ') }}: the certificate covers a host nothing routes.
    </p>
    <div>
      <Button variant="outline" size="sm" class="gap-1" @click="addElement(doc, [...TLS], { hosts: [] })">
        <Plus class="size-3.5" />
        Add TLS
      </Button>
    </div>
  </section>
</template>
