<script lang="ts" setup>
/**
 * TablePagination -- Pagination bar for the resource table.
 *
 * Placed between VirtualTable and ResourceTableFooter.
 * Shows current page, total pages, prev/next navigation, page size selector,
 * and total filtered item count.
 *
 * Hidden at parent level (v-if="isPaginated") when pagination is disabled.
 */

/** Available page size presets for resource table pagination */
const PAGE_SIZE_OPTIONS = [200, 500, 1000] as const

const props = defineProps<{
  /** Current page (0-based) */
  page: number
  /** Total number of pages */
  totalPages: number
  /** Items per page */
  pageSize: number
  /** Total filtered item count (before pagination) */
  totalFilteredCount: number
}>()

const emit = defineEmits<{
  'update:page': [page: number]
  'update:pageSize': [size: number]
}>()

function onPrev() {
  if (props.page > 0) {
    emit('update:page', props.page - 1)
  }
}

function onNext() {
  if (props.page < props.totalPages - 1) {
    emit('update:page', props.page + 1)
  }
}

function onPageSize(size: number) {
  emit('update:pageSize', size)
}
</script>

<template>
  <div class="table-pagination">
    <!-- Navigation -->
    <div class="pagination-nav">
      <button
        class="page-btn"
        :disabled="page === 0"
        title="Previous page (Alt+Left)"
        @click="onPrev"
      >
        Prev
      </button>
      <span class="page-info">
        Page {{ page + 1 }} of {{ totalPages }}
      </span>
      <button
        class="page-btn"
        :disabled="page >= totalPages - 1"
        title="Next page (Alt+Right)"
        @click="onNext"
      >
        Next
      </button>
    </div>

    <!-- Page size selector + total count -->
    <div class="pagination-meta">
      <div class="page-size-group">
        <button
          v-for="size in PAGE_SIZE_OPTIONS"
          :key="size"
          class="page-btn"
          :class="{ 'page-btn--active': pageSize === size }"
          @click="onPageSize(size)"
        >
          {{ size }}
        </button>
      </div>
      <span class="total-count">{{ totalFilteredCount }} items</span>
    </div>
  </div>
</template>

<style scoped>
.table-pagination {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 4px 12px;
  border-top: 1px solid var(--border);
  background: var(--card);
  font-size: 0.8125rem;
  color: var(--foreground);
  flex-shrink: 0;
}

.pagination-nav {
  display: flex;
  align-items: center;
  gap: 8px;
}

.pagination-meta {
  display: flex;
  align-items: center;
  gap: 12px;
}

.page-size-group {
  display: flex;
  gap: 4px;
}

.page-info {
  color: var(--muted-foreground);
  white-space: nowrap;
}

.total-count {
  color: var(--muted-foreground);
  white-space: nowrap;
}

.page-btn {
  padding: 2px 8px;
  font-size: 0.8125rem;
  background: transparent;
  border: 1px solid var(--border);
  border-radius: 4px;
  color: var(--foreground);
  cursor: pointer;
  transition: all 0.15s ease;
}

.page-btn:hover:not(:disabled) {
  background: var(--accent);
}

.page-btn:disabled {
  opacity: 0.5;
  cursor: not-allowed;
}

.page-btn--active {
  background: var(--primary);
  color: var(--primary-foreground);
  border-color: var(--primary);
}
</style>
