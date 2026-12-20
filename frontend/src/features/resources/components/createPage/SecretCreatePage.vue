<script setup lang="ts">
/**
 * SecretCreatePage — the create page of a Secret: the type first, then the
 * type's own fields (a registry login, a TLS pair, a username and password,
 * an SSH key) and "Additional keys", or plain keys for Opaque and any other
 * type; the size in the request against the 1 MiB limits, and immutable — in the
 * frame every create page shares (CreatePageShell). State: useSecretForm,
 * created here so the frame's fields and the composer edit one object.
 *
 * Values are hidden while typed and masked in the preview. Inputs ask
 * browsers and password managers not to offer saving them.
 */
import { computed, ref, watch } from 'vue'
import { Input } from '@/components/ui/input'
import ChoiceMenu from '@/components/ChoiceMenu.vue'
import CreatePageShell from './CreatePageShell.vue'
import DataRowsEditor from './DataRowsEditor.vue'
import DataValueInput from './DataValueInput.vue'
import DocField from '../createForm/DocField.vue'
import { useContextStore } from '@/stores/contextStore'
import { useSecretForm } from '../../composables/useSecretForm'
import { MAX_MANIFEST_BYTES, formatSize } from '../../createForm/objectSize'
import { IMMUTABLE_OPTIONS, emptyValue, type DataRow } from '../../createForm/dataRows'
import { OTHER_TYPE, TYPE_OPTIONS, loginErrorKey, pemHint, type RegistryLogin } from '../../createForm/secretKinds'
import { pageModel } from '../../composables/useCreatePage'
import type { CreateTarget } from '../../createForm/createTargets'

const props = defineProps<{
  clusterId: string
  target: CreateTarget
  startNamespace: string
}>()

const context = useContextStore()
const form = useSecretForm({
  clusterId: props.clusterId,
  target: props.target,
  namespace: props.startNamespace || context.namespace || '',
})
const { doc, state, layout } = form

const typeChoice = computed({
  get: () => (state.value.other ? OTHER_TYPE : state.value.type),
  set: (value: string) => {
    if (value === OTHER_TYPE) void form.chooseType('', true)
    else void form.chooseType(value, false)
  },
})

/**
 * The type name being typed ("Other type"): it is taken on blur or Enter, not
 * per letter — a name that becomes a known type mid-word would switch the
 * layout (and ask) under the cursor. A switch refused leaves the field showing
 * the type the Secret still has.
 */
const typeName = ref(state.value.type)
watch(() => state.value.type, type => { typeName.value = type })
async function commitTypeName(): Promise<void> {
  await form.chooseType(typeName.value.trim(), true)
  typeName.value = state.value.type
}

const own = (key: string) => state.value.own[key] ?? emptyValue()
const text = (key: string) => own(key).text
const errorOf = (row: DataRow) => form.keyErrors.value.get(row.id) ?? form.keyError(row.key)
const loginError = (field: keyof RegistryLogin) => doc.errors[loginErrorKey(field)]

const LOGIN_FIELDS: { field: keyof RegistryLogin; label: string; required: boolean; type?: string; autocomplete: string }[] = [
  { field: 'server', label: 'Registry server', required: true, autocomplete: 'off' },
  { field: 'username', label: 'Username', required: true, autocomplete: 'off' },
  { field: 'password', label: 'Password or token', required: true, type: 'password', autocomplete: 'new-password' },
  { field: 'email', label: 'Email', required: false, autocomplete: 'off' },
]

const model = pageModel(form, { dirty: form.dirty })
</script>

<template>
  <CreatePageShell :cluster-id="clusterId" :target="target" :model="model">
    <div class="grid grid-cols-2 gap-4">
      <div class="flex flex-col gap-1.5">
        <span class="text-sm font-medium">Type</span>
        <ChoiceMenu v-model="typeChoice" name="Type" wide :options="TYPE_OPTIONS" />
        <p v-if="doc.errors.type && !state.other" class="text-xs text-destructive" data-testid="secret-type-error">{{ doc.errors.type }}</p>
      </div>
      <div v-if="state.other" class="flex flex-col gap-1.5">
        <label for="secret-type-name" class="text-sm font-medium">Type name<span class="text-destructive"> *</span></label>
        <Input
          id="secret-type-name"
          v-model="typeName"
          placeholder="example.com/my-type"
          class="font-mono"
          :aria-invalid="Boolean(doc.errors.type) || undefined"
          @blur="commitTypeName"
          @keydown.enter="commitTypeName"
        />
        <p v-if="doc.errors.type" class="text-xs text-destructive">{{ doc.errors.type }}</p>
      </div>
    </div>

    <section class="flex flex-col gap-3">
      <div class="flex items-baseline justify-between gap-2">
        <h2 class="text-sm font-medium">Data</h2>
        <span class="text-xs text-muted-foreground" data-testid="data-size">
          {{ formatSize(form.sendSize.value) }} of {{ formatSize(MAX_MANIFEST_BYTES) }}
        </span>
      </div>
      <p v-if="doc.errors.data" class="text-sm text-destructive" data-testid="data-error">{{ doc.errors.data }}</p>
      <p v-if="doc.errors.stringData" class="text-sm text-destructive">{{ doc.errors.stringData }}</p>

      <div v-if="layout === 'dockerconfigjson'" class="grid grid-cols-2 gap-4" data-testid="secret-login">
        <div v-for="item in LOGIN_FIELDS" :key="item.field" class="flex flex-col gap-1.5">
          <label :for="`login-${item.field}`" class="text-sm font-medium">
            {{ item.label }}<span v-if="item.required" class="text-destructive"> *</span>
          </label>
          <Input
            :id="`login-${item.field}`"
            :model-value="state.login[item.field]"
            :type="item.type"
            :autocomplete="item.autocomplete"
            spellcheck="false"
            data-1p-ignore
            data-lpignore="true"
            :aria-invalid="Boolean(loginError(item.field)) || undefined"
            @update:model-value="form.setLogin(item.field, String($event))"
          />
          <p v-if="loginError(item.field)" class="text-xs text-destructive">{{ loginError(item.field) }}</p>
        </div>
        <p v-if="form.keyError('.dockerconfigjson')" class="col-span-2 text-xs text-destructive">{{ form.keyError('.dockerconfigjson') }}</p>
        <p class="col-span-2 text-xs text-muted-foreground">One registry; for more, open the Secret in YAML.</p>
      </div>

      <div v-else-if="layout === 'tls'" class="flex flex-col gap-4" data-testid="secret-tls">
        <div v-for="item in [{ key: 'tls.crt', what: 'certificate' as const }, { key: 'tls.key', what: 'key' as const }]" :key="item.key" class="flex flex-col gap-1.5">
          <span class="font-mono text-sm font-medium">{{ item.key }}<span class="text-destructive"> *</span></span>
          <DataValueInput
            :model-value="own(item.key)"
            :secret="item.what === 'key'"
            :label="item.key"
            :placeholder="item.what === 'certificate' ? '-----BEGIN CERTIFICATE-----' : '-----BEGIN PRIVATE KEY-----'"
            :invalid="Boolean(form.keyError(item.key))"
            @update:model-value="form.setOwn(item.key, $event)"
            @file="value => form.setOwn(item.key, value)"
          />
          <p v-if="form.keyError(item.key)" class="text-xs text-destructive">{{ form.keyError(item.key) }}</p>
          <p v-else-if="pemHint(own(item.key), item.what)" class="text-xs text-status-warning">{{ pemHint(own(item.key), item.what) }}</p>
        </div>
      </div>

      <div v-else-if="layout === 'basic-auth'" class="grid grid-cols-2 gap-4" data-testid="secret-basic-auth">
        <div class="flex flex-col gap-1.5">
          <label for="basic-username" class="text-sm font-medium">Username</label>
          <Input
            id="basic-username" :model-value="text('username')" autocomplete="off" spellcheck="false" data-1p-ignore data-lpignore="true"
            :aria-invalid="Boolean(form.keyError('username')) || undefined"
            @update:model-value="form.setOwn('username', { text: String($event), binary: null })"
          />
          <p v-if="form.keyError('username')" class="text-xs text-destructive">{{ form.keyError('username') }}</p>
        </div>
        <div class="flex flex-col gap-1.5">
          <label for="basic-password" class="text-sm font-medium">Password</label>
          <Input
            id="basic-password" type="password" :model-value="text('password')" autocomplete="new-password" data-1p-ignore data-lpignore="true"
            :aria-invalid="Boolean(form.keyError('password')) || undefined"
            @update:model-value="form.setOwn('password', { text: String($event), binary: null })"
          />
          <p v-if="form.keyError('password')" class="text-xs text-destructive">{{ form.keyError('password') }}</p>
        </div>
      </div>

      <div v-else-if="layout === 'ssh-auth'" class="flex flex-col gap-1.5" data-testid="secret-ssh-auth">
        <span class="font-mono text-sm font-medium">ssh-privatekey<span class="text-destructive"> *</span></span>
        <DataValueInput
          :model-value="own('ssh-privatekey')"
          secret
          label="ssh-privatekey"
          placeholder="-----BEGIN OPENSSH PRIVATE KEY-----"
          :invalid="Boolean(form.keyError('ssh-privatekey'))"
          @update:model-value="form.setOwn('ssh-privatekey', $event)"
          @file="value => form.setOwn('ssh-privatekey', value)"
        />
        <p v-if="form.keyError('ssh-privatekey')" class="text-xs text-destructive">{{ form.keyError('ssh-privatekey') }}</p>
      </div>

      <h3 v-if="layout !== 'opaque'" class="text-sm font-medium text-muted-foreground">Additional keys</h3>
      <DataRowsEditor :rows="state.rows" :error-of="errorOf" secret @update:rows="form.setRows" />
    </section>

    <div class="max-w-xs">
      <DocField
        :path="['immutable']" label="Immutable" kind="choice" type="boolean" :options="IMMUTABLE_OPTIONS"
        hint="The data of an immutable Secret cannot be changed later."
      />
    </div>
  </CreatePageShell>
</template>
