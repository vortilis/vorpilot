<!--
  KubeconfigUserDetails — what the kubeconfig page shows of a user: how it
  signs in, its client certificate (whose CN and O are the Kubernetes user
  name and groups), a static token's JWT claims, an exec plugin (command and
  where it was found, arguments with secrets masked, environment names, how
  it signs in, the install hint), an auth-provider and impersonation. The
  model carries no secret, so nothing here is one.
-->
<script setup lang="ts">
import type { backend } from '../../../wailsjs/go/models'
import { authSummary, interactionLabel } from './kubeconfigLabels'

defineProps<{
  user: backend.KubeconfigViewUser
}>()

/** A date from RFC3339, as the messages write it. */
function day(value: string): string {
  return value.slice(0, 10)
}
</script>

<template>
  <div class="space-y-4" data-testid="kubeconfig-user-details">
    <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5">
      <dt class="text-muted-foreground">Signs in with</dt>
      <dd>{{ authSummary(user) }}</dd>

      <template v-if="user.certificate">
        <dt class="text-muted-foreground">User name</dt>
        <dd class="truncate">{{ user.certificate.commonName || '—' }}</dd>
        <dt class="text-muted-foreground">Groups</dt>
        <dd>{{ user.certificate.organizations.join(', ') || '—' }}</dd>
        <dt class="text-muted-foreground">Issued by</dt>
        <dd class="truncate">{{ user.certificate.issuer || '—' }}</dd>
        <dt class="text-muted-foreground">Expires</dt>
        <dd>{{ day(user.certificate.notAfter) }}</dd>
      </template>
      <template v-if="user.certificateFile">
        <dt class="text-muted-foreground">Certificate</dt>
        <dd class="break-all font-mono text-xs">{{ user.certificateFile }}</dd>
      </template>
      <template v-if="user.keyFile">
        <dt class="text-muted-foreground">Key</dt>
        <dd class="break-all font-mono text-xs">{{ user.keyFile }}</dd>
      </template>

      <template v-if="user.token?.jwt">
        <dt class="text-muted-foreground">Token issuer</dt>
        <dd class="break-all">{{ user.token.issuer || '—' }}</dd>
        <dt class="text-muted-foreground">Subject</dt>
        <dd class="break-all">{{ user.token.subject || '—' }}</dd>
        <dt class="text-muted-foreground">Expires</dt>
        <dd>{{ user.token.expires ? day(user.token.expires) : 'never' }}</dd>
      </template>
      <template v-if="user.tokenFile">
        <dt class="text-muted-foreground">Token file</dt>
        <dd class="break-all font-mono text-xs">{{ user.tokenFile }}</dd>
      </template>
      <template v-if="user.username">
        <dt class="text-muted-foreground">User name</dt>
        <dd class="truncate">{{ user.username }}</dd>
      </template>
    </dl>

    <div v-if="user.exec" class="space-y-1.5" data-testid="kubeconfig-exec">
      <p class="text-xs font-medium text-muted-foreground">Exec plugin</p>
      <dl class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5">
        <dt class="text-muted-foreground">Command</dt>
        <dd class="break-all font-mono text-xs">{{ user.exec.command || '—' }}</dd>
        <dt class="text-muted-foreground">Found at</dt>
        <dd class="break-all font-mono text-xs" :class="{ 'text-status-error': !user.exec.path }">
          {{ user.exec.path || 'not found on PATH' }}
        </dd>
        <dt class="text-muted-foreground">Sign-in</dt>
        <dd>{{ interactionLabel(user.exec.interaction) }}</dd>
        <dt class="text-muted-foreground">API version</dt>
        <dd class="break-all text-xs">{{ user.exec.apiVersion || '—' }}</dd>
        <template v-if="user.exec.args.length || user.exec.hiddenArgs">
          <dt class="text-muted-foreground">Arguments</dt>
          <dd class="break-all font-mono text-xs">
            <template v-if="user.exec.hiddenArgs">{{ user.exec.hiddenArgs }} hidden (a script may hold secrets)</template>
            <template v-else>{{ user.exec.args.join(' ') }}</template>
          </dd>
        </template>
        <template v-if="user.exec.env.length">
          <dt class="text-muted-foreground">Environment</dt>
          <dd class="break-all font-mono text-xs">{{ user.exec.env.join(', ') }}</dd>
        </template>
      </dl>
      <p v-if="!user.exec.path && user.exec.installHint" class="whitespace-pre-line text-xs text-muted-foreground">
        {{ user.exec.installHint }}
      </p>
    </div>

    <dl v-if="user.authProvider" class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5">
      <dt class="text-muted-foreground">Auth-provider</dt>
      <dd>{{ user.authProvider.name }}</dd>
      <dt class="text-muted-foreground">Settings</dt>
      <dd class="break-all font-mono text-xs">{{ user.authProvider.configKeys.join(', ') || '—' }}</dd>
    </dl>

    <dl v-if="user.actsAs || user.actsAsGroups.length" class="grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1.5">
      <dt class="text-muted-foreground">Acts as</dt>
      <dd class="break-all">{{ user.actsAs || '—' }}</dd>
      <template v-if="user.actsAsUid">
        <dt class="text-muted-foreground">UID</dt>
        <dd class="break-all">{{ user.actsAsUid }}</dd>
      </template>
      <template v-if="user.actsAsGroups.length">
        <dt class="text-muted-foreground">Groups</dt>
        <dd class="break-all">{{ user.actsAsGroups.join(', ') }}</dd>
      </template>
      <template v-if="user.actsAsExtraKeys.length">
        <dt class="text-muted-foreground">Extra</dt>
        <dd class="break-all">{{ user.actsAsExtraKeys.join(', ') }}</dd>
      </template>
    </dl>
  </div>
</template>
