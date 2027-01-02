import { monthLabel, rangeLabel, shiftMonth } from './month'

// How far apart the figures over time are.
export type Interval = 'day' | 'week' | 'month' | 'quarter'

// PERIODS are the choices for a whole page, Insights or Investments, in order.
export const PERIODS = [
  { key: 'month', label: 'This month' },
  { key: 'last-month', label: 'Last month' },
  { key: '3m', label: '3M' },
  { key: '6m', label: '6M' },
  { key: '1y', label: '1Y' },
  { key: '3y', label: '3Y' },
  { key: 'all', label: 'All time' },
  { key: 'custom', label: 'Custom' },
] as const
export type PeriodKey = (typeof PERIODS)[number]['key']

type PresetKey = Exclude<PeriodKey, 'custom'>

// PeriodChoice is what the user picked. Custom days are both included.
export type PeriodChoice = { key: PresetKey } | { key: 'custom'; from: string; to: string }

// DateSpan is the days [from, to) as YYYY-MM-DD.
export type DateSpan = { from: string; to: string }

export type Period = DateSpan & {
  key: PeriodKey
  interval: Interval
  // The days it covers, in words.
  label: string
  // The days it is fair to compare with: the same part of the month or year
  // before, else as many days just before. Null for all time.
  previous: (DateSpan & { label: string }) | null
  // Over before today, so its net worth is a closing value and not today's.
  past: boolean
}

const DAY = 86_400_000
const time = (date: string) => Date.parse(`${date}T00:00:00Z`)
const iso = (ms: number) => new Date(ms).toISOString().slice(0, 10)

export const addDays = (date: string, days: number) => iso(time(date) + days * DAY)

// addMonths keeps the day, or takes the last one of a shorter month.
export function addMonths(date: string, months: number): string {
  const [y, m, d] = date.split('-').map(Number)
  const last = new Date(Date.UTC(y, m + months, 0)).getUTCDate()
  return iso(Date.UTC(y, m - 1 + months, Math.min(d, last)))
}

const monthStart = (date: string) => `${date.slice(0, 7)}-01`

// periodOf turns a choice into days. `start` is the first day with data, for
// all time, and `day` is today where the user is.
export function periodOf(choice: PeriodChoice, day: string, start?: string | null): Period {
  const end = addDays(day, 1)
  const month = monthStart(day)
  const make = (from: string, to: string, interval: Interval, before: DateSpan | null): Period => ({
    key: choice.key, from, to, interval, label: rangeLabel(from, to), past: to <= day,
    previous: before && { ...before, label: rangeLabel(before.from, before.to) },
  })
  const justBefore = (from: string, to: string) => ({ from: iso(2 * time(from) - time(to)), to: from })
  const monthsEarlier = (from: string, months: number) => ({ from: addMonths(from, -months), to: addDays(addMonths(day, -months), 1) })
  switch (choice.key) {
    case 'month':
      return make(month, end, 'day', monthsEarlier(month, 1))
    case 'last-month':
      return make(addMonths(month, -1), month, 'day', { from: addMonths(month, -2), to: addMonths(month, -1) })
    case '3m': {
      const from = addMonths(day, -3)
      return make(from, end, 'day', justBefore(from, end))
    }
    case '6m': {
      // Weeks start on Sunday.
      const at = addMonths(day, -6)
      const from = addDays(at, -new Date(time(at)).getUTCDay())
      return make(from, end, 'week', justBefore(from, end))
    }
    case '1y': {
      const from = addMonths(month, -11)
      return make(from, end, 'month', monthsEarlier(from, 12))
    }
    case '3y': {
      const from = addMonths(month, -33 - ((Number(month.slice(5, 7)) - 1) % 3))
      return make(from, end, 'quarter', monthsEarlier(from, 36))
    }
    case 'all': {
      const from = start && start < day ? start : month
      return make(from, end, readable(from, end), null)
    }
    case 'custom': {
      const { from } = choice
      const to = addDays(choice.to, 1)
      const wholeMonth = from === monthStart(from) && to === addMonths(from, 1)
      return make(from, to, readable(from, to), wholeMonth ? { from: addMonths(from, -1), to: from } : justBefore(from, to))
    }
  }
}

// readable is the finest interval that still leaves a chart of these days clear.
function readable(from: string, to: string): Interval {
  const days = (time(to) - time(from)) / DAY
  return days <= 100 ? 'day' : days <= 190 ? 'week' : days <= 750 ? 'month' : 'quarter'
}

export const isDay = (s: string | null): s is string => s != null && /^\d{4}-\d{2}-\d{2}$/.test(s) && !Number.isNaN(time(s)) && iso(time(s)) === s

// The choice is kept in the page address, so a reload and the way back keep it.
// `usual` is what a page starts with, and is not in the address.
export function readChoice(params: URLSearchParams, usual: PresetKey = 'month'): PeriodChoice {
  const [from, to] = [params.get('from'), params.get('to')]
  // A link to certain days may leave out that they are custom ones.
  const key = PERIODS.find((p) => p.key === params.get('period'))?.key ?? (from && to ? 'custom' : usual)
  if (key !== 'custom') return { key }
  return isDay(from) && isDay(to) && from <= to ? { key, from, to } : { key: usual }
}

export function writeChoice(params: URLSearchParams, choice: PeriodChoice, usual: PresetKey = 'month'): URLSearchParams {
  const next = new URLSearchParams(params)
  for (const name of ['period', 'from', 'to']) next.delete(name)
  if (choice.key !== usual) next.set('period', choice.key)
  if (choice.key === 'custom') {
    next.set('from', choice.from)
    next.set('to', choice.to)
  }
  return next
}

const format = (date: string, options: Intl.DateTimeFormatOptions) =>
  new Date(time(date)).toLocaleString('en-US', { ...options, timeZone: 'UTC' })

// stepLabel names the days of one step: a day, a whole month or quarter, or a range.
export function stepLabel({ from, to }: DateSpan): string {
  if (from === monthStart(from) && to === addMonths(from, 1)) return monthLabel(from.slice(0, 7))
  if (from === monthStart(from) && to === addMonths(from, 3)) return `Q${quarter(from)} ${from.slice(0, 4)}`
  return rangeLabel(from, to)
}

const quarter = (date: string) => Math.ceil(Number(date.slice(5, 7)) / 3)

// stepTick is the short name of a step under a chart.
export function stepTick(from: string, interval: Interval): string {
  const year = `’${from.slice(2, 4)}`
  if (interval === 'quarter') return `Q${quarter(from)} ${year}`
  return interval === 'month' ? `${format(from, { month: 'short' })} ${year}` : format(from, { month: 'short', day: 'numeric' })
}

// closingLabel names the day a value was read, or the month it closes.
export function closingLabel(date: string, interval: Interval): string {
  const next = addDays(date, 1)
  const closes = (interval === 'month' || interval === 'quarter') && next === monthStart(next)
  return closes ? monthLabel(date.slice(0, 7)) : format(date, { month: 'short', day: 'numeric', year: 'numeric' })
}

export const INTERVALS: Record<Interval, { name: string; caption: string }> = {
  day: { name: 'Daily', caption: 'Day by day' },
  week: { name: 'Weekly', caption: 'Week by week' },
  month: { name: 'Monthly', caption: 'Month by month' },
  quarter: { name: 'Quarterly', caption: 'Quarter by quarter' },
}


// The calendar month a choice stands for when it covers exactly one month.
export function choiceMonth(choice: PeriodChoice, day: string): string | null {
  const current = day.slice(0, 7)
  if (choice.key === 'month') return current
  if (choice.key === 'last-month') return shiftMonth(current, -1)
  if (choice.key !== 'custom') return null
  const { from, to } = choice
  if (from.slice(8, 10) !== '01') return null
  const month = from.slice(0, 7)
  if (to !== addDays(addMonths(from, 1), -1)) return null
  return month
}

// monthChoice names a calendar month in the same terms as the shared time.
export function monthChoice(month: string, day: string): PeriodChoice {
  const current = day.slice(0, 7)
  if (month >= current) return { key: 'month' }
  if (month === shiftMonth(current, -1)) return { key: 'last-month' }
  const from = `${month}-01`
  return { key: 'custom', from, to: addDays(addMonths(from, 1), -1) }
}

// stepMonthChoice moves a single-month choice one calendar month, if it is one.
export function stepMonthChoice(choice: PeriodChoice, day: string, delta: number): PeriodChoice | null {
  const month = choiceMonth(choice, day)
  if (!month) return null
  return monthChoice(shiftMonth(month, delta), day)
}

// monthOfChoice is the month Budgets shows: the month of the last day the
// shared choice covers, capped at this month (null is this month).
export function monthOfChoice(choice: PeriodChoice, day: string): string | null {
  const period = periodOf(choice, day)
  const last = addDays(period.to, -1)
  const month = last.slice(0, 7)
  return month < day.slice(0, 7) ? month : null
}
