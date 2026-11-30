/**
 * Shared test fixture for ServerColumn creation.
 * Used across column-related test files to avoid factory duplication.
 */
import type { ServerColumn } from '@/config/columnTypes'

/**
 * Create a minimal ServerColumn for testing.
 * @param key - Column key identifier
 * @param cellIndex - Cell index (default 0)
 * @param overrides - Optional partial overrides
 */
export function col(key: string, cellIndex = 0, overrides?: Partial<ServerColumn>): ServerColumn {
  return {
    key,
    header: key.toUpperCase(),
    type: 'text',
    priority: 0,
    cellIndex,
    ...overrides,
  }
}
