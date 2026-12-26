import type { Period } from './period'
import { dayBefore } from './spendingLink'
import type { Scope } from '../types/scope'

// The requested range survives the trip even if priced history begins later.
// An asset opens on all its history: it can be sold for longer than a year.
export function investmentLink({ account, asset, period, scope, pin }: {
  account?: number; asset?: number; period?: Period; scope?: Scope; pin?: string
}) {
  const params = new URLSearchParams()
  if (account) params.set('account', String(account))
  if (asset) {
    params.set('panel', 'holding')
    params.set('asset', String(asset))
    params.set('period', 'all')
  }
  if (period) {
    params.set('period', 'custom')
    params.set('from', period.from)
    params.set('to', dayBefore(period.to))
    if (pin) {
      // A shorter shared history can otherwise turn a month-end point
      // into a weekly series that has no point on that date.
      params.set('pin', pin)
      params.set('interval', period.interval)
    }
  }
  return (scope === 'household' ? '/h' : '') + '/investments?' + params.toString()
}
