<script setup lang="ts">
/**
 * FilterSyntaxHelp - Tooltip content with filter syntax reference
 *
 * Shows available filter operators:
 * - space: AND
 * - comma: OR
 * - !: NOT
 * - col:: Column match
 */
</script>

<template>
  <div class="text-xs space-y-2 p-1">
    <div class="font-medium text-foreground">Filter Syntax</div>

    <div class="grid grid-cols-[auto_1fr] gap-x-3 gap-y-0.5">
      <span class="font-bold font-mono">space</span>
      <span class="text-muted-foreground">AND</span>
      <span class="font-bold font-mono">,</span>
      <span class="text-muted-foreground">OR</span>
      <span class="font-bold font-mono">!</span>
      <span class="text-muted-foreground">NOT</span>
      <span class="font-bold font-mono">col:</span>
      <span class="text-muted-foreground">Column match</span>
    </div>

    <div class="border-t border-border pt-2 space-y-0.5 text-muted-foreground">
      <div><code>nginx running</code> — both</div>
      <div><code>nginx, redis</code> — either</div>
      <div><code>!pending</code> — exclude</div>
      <div><code>status:Run</code> — column</div>
    </div>

    <div class="text-[10px] text-muted-foreground/70">
      Priority: NOT &gt; AND &gt; OR
    </div>
  </div>
</template>
