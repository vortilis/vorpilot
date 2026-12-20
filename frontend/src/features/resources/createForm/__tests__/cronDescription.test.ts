/**
 * cronDescription.test.ts — a schedule in words: five fields through
 * cronstrue, macros from our table, nothing for what Kubernetes does not take.
 */
import { describe, expect, it } from 'vitest'
import { describeSchedule, loadDescriber } from '../cronDescription'

describe('describeSchedule', () => {
  it('describes five fields in 24-hour time', async () => {
    const describer = await loadDescriber()
    expect(describeSchedule(describer, '*/5 * * * *')).toBe('Every 5 minutes')
    expect(describeSchedule(describer, '30 14 * * 1')).toBe('At 14:30, only on Monday')
  })

  it('describes the macros itself', async () => {
    const describer = await loadDescriber()
    expect(describeSchedule(describer, '@daily')).toBe('At 00:00')
    expect(describeSchedule(describer, '@HOURLY')).toBe('At minute 0 of every hour')
    expect(describeSchedule(describer, '@every 5m')).toBeNull()
  })

  it('says nothing about empty, six-field or broken schedules', async () => {
    const describer = await loadDescriber()
    expect(describeSchedule(describer, '  ')).toBeNull()
    expect(describeSchedule(describer, '0 0 12 * * ?')).toBeNull()
    expect(describeSchedule(describer, '99 * * * *')).toBeNull()
  })
})
