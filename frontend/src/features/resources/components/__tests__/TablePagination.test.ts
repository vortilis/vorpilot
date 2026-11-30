/**
 * TablePagination.test.ts -- Unit tests for TablePagination component.
 *
 * Tests cover:
 * - Page info rendering (1-based display)
 * - Prev/Next button disabled states
 * - Prev/Next click emits update:page
 * - Page size buttons emit update:pageSize
 * - Active page size visual distinction
 * - Total filtered count display
 */

import { describe, test, expect } from 'vitest'
import { mount } from '@vue/test-utils'
import TablePagination from '../TablePagination.vue'

function defaultProps(overrides: Record<string, unknown> = {}) {
  return {
    page: 0,
    totalPages: 5,
    pageSize: 200,
    totalFilteredCount: 583,
    ...overrides,
  }
}

describe('TablePagination -- page info', () => {
  test('renders "Page 1 of 5" with 1-based display', () => {
    const wrapper = mount(TablePagination, { props: defaultProps() })
    expect(wrapper.text()).toContain('Page 1 of 5')
  })

  test('renders "Page 3 of 5" when page=2', () => {
    const wrapper = mount(TablePagination, { props: defaultProps({ page: 2 }) })
    expect(wrapper.text()).toContain('Page 3 of 5')
  })
})

describe('TablePagination -- prev/next buttons', () => {
  test('prev button disabled on first page', () => {
    const wrapper = mount(TablePagination, { props: defaultProps({ page: 0 }) })
    const prevBtn = wrapper.findAll('button').find(b => b.text() === 'Prev')!
    expect(prevBtn.attributes('disabled')).toBeDefined()
  })

  test('next button disabled on last page', () => {
    const wrapper = mount(TablePagination, { props: defaultProps({ page: 4, totalPages: 5 }) })
    const nextBtn = wrapper.findAll('button').find(b => b.text() === 'Next')!
    expect(nextBtn.attributes('disabled')).toBeDefined()
  })

  test('prev click emits update:page with page-1', async () => {
    const wrapper = mount(TablePagination, { props: defaultProps({ page: 2 }) })
    const prevBtn = wrapper.findAll('button').find(b => b.text() === 'Prev')!
    await prevBtn.trigger('click')
    expect(wrapper.emitted('update:page')).toEqual([[1]])
  })

  test('next click emits update:page with page+1', async () => {
    const wrapper = mount(TablePagination, { props: defaultProps({ page: 2 }) })
    const nextBtn = wrapper.findAll('button').find(b => b.text() === 'Next')!
    await nextBtn.trigger('click')
    expect(wrapper.emitted('update:page')).toEqual([[3]])
  })
})

describe('TablePagination -- page size', () => {
  test('page size buttons emit update:pageSize', async () => {
    const wrapper = mount(TablePagination, { props: defaultProps({ pageSize: 200 }) })
    const btn500 = wrapper.findAll('button').find(b => b.text() === '500')!
    await btn500.trigger('click')
    expect(wrapper.emitted('update:pageSize')).toEqual([[500]])
  })

  test('active page size button has active class', () => {
    const wrapper = mount(TablePagination, { props: defaultProps({ pageSize: 500 }) })
    const btn500 = wrapper.findAll('button').find(b => b.text() === '500')!
    expect(btn500.classes()).toContain('page-btn--active')

    const btn200 = wrapper.findAll('button').find(b => b.text() === '200')!
    expect(btn200.classes()).not.toContain('page-btn--active')
  })
})

describe('TablePagination -- total count', () => {
  test('displays total filtered count', () => {
    const wrapper = mount(TablePagination, { props: defaultProps({ totalFilteredCount: 583 }) })
    expect(wrapper.text()).toContain('583 items')
  })
})
