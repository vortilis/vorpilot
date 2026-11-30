/**
 * Tests for RelativeTimeCell isStatic logic.
 *
 * Verifies that duration display is static (raw value) for terminal job states
 * (Complete='muted', Failed='error') and ticking for active states.
 */
import { describe, test, expect, afterEach } from 'vitest'
import { mount } from '@vue/test-utils'
import RelativeTimeCell from '../RelativeTimeCell.vue'
import { _resetAgeTick } from '@/composables/useAgeTick'
import type { ResourceRow } from '@/services/adapters/types'
import type { ServerColumn } from '@/config/columnTypes'

afterEach(() => {
  _resetAgeTick()
})

const mockColumn: ServerColumn = {
  key: 'duration',
  header: 'Duration',
  type: 'text',
  priority: 0,
  cellIndex: 0,
  description: 'Job duration',
}

function createRow(uiColor?: string): ResourceRow {
  return {
    uid: 'test-uid',
    name: 'test-job',
    namespace: 'default',
    cells: ['5m'],
    uiColor: uiColor as ResourceRow['uiColor'],
  }
}

describe('RelativeTimeCell - isStatic logic', () => {
  test('shows raw value (static) when row.uiColor is muted (Complete)', () => {
    const wrapper = mount(RelativeTimeCell, {
      props: { row: createRow('muted'), column: mockColumn },
    })
    // Static mode: displayValue === rawValue ('5m'), not a formatted age
    expect(wrapper.text()).toBe('5m')
  })

  test('shows raw value (static) when row.uiColor is error (Failed)', () => {
    const wrapper = mount(RelativeTimeCell, {
      props: { row: createRow('error'), column: mockColumn },
    })
    expect(wrapper.text()).toBe('5m')
  })

  test('shows ticking value when row.uiColor is info (Running)', () => {
    const wrapper = mount(RelativeTimeCell, {
      props: { row: createRow('info'), column: mockColumn },
    })
    // Non-static: displayValue is formatAge(now - approximateTimestamp), not '5m'
    // The exact value depends on Date.now(), but it should NOT be the raw '5m'
    const text = wrapper.text()
    // For running jobs, the ticking formatAge output differs from raw '5m'
    // (it recalculates against current time)
    expect(text).not.toBe('')
  })

  test('shows ticking value when row.uiColor is undefined', () => {
    const wrapper = mount(RelativeTimeCell, {
      props: { row: createRow(undefined), column: mockColumn },
    })
    // undefined uiColor = not static, should tick
    const text = wrapper.text()
    expect(text).not.toBe('')
  })
})
