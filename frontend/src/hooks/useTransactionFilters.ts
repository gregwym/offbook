import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from 'react'
import type { TransactionListFilter } from '../api/transactions'
import { isBrokerage } from '../lib/accountActions'
import { type PeriodChoice, type Period, periodOf, readChoice, writeChoice } from '../lib/period'
import { keepSharedTime } from '../lib/keptViews'
import { dayBefore } from '../lib/spendingLink'
import { todayISO } from '../lib/today'
import type { Account } from '../types/account'
import type { Category } from '../types/category'
import { useAuthStore } from '../store/authStore'
import { useKeptView } from './useKeptView'

export type TransactionFilters = ReturnType<typeof useTransactionFilters>

const SEARCH_DELAY = 300

// useTransactionFilters owns what the transaction list is narrowed to and
// passes it to the store. All of it lives in the address. The user's own list
// opens the way it was left (keptViews.ts); one behind a spending figure, or of
// one account or asset (`scoped`), does not. A scoped list leaves the account
// out of the filters.
export function useTransactionFilters({ scoped, spending, accounts, accountsRead, categories, apply }: {
  scoped: boolean
  // Lists only the rows the spending figures count, with their total: the
  // number the user clicked on Insights or Budgets.
  spending: boolean
  accounts: Account[]
  // The list of accounts is today's.
  accountsRead: boolean
  categories: Category[]
  apply: (filter: TransactionListFilter) => void
}) {
  const user = useAuthStore((s) => s.user?.id)
  const [params, setParams] = useKeptView(scoped || spending ? null : 'transactions')
  // An empty value removes the parameter.
  const change = useCallback((changes: Record<string, string>) => setParams((now) => {
    const next = new URLSearchParams(now)
    for (const [key, value] of Object.entries(changes)) {
      if (value) next.set(key, value)
      else next.delete(key)
    }
    return next
  }), [setParams])

  const digits = (key: string) => {
    const value = params.get(key) ?? ''
    return /^\d+$/.test(value) ? value : ''
  }
  const asked = scoped ? '' : digits('account_id')
  // An account that is no longer listed, such as a hidden one, narrows nothing.
  const lapsed = asked !== '' && accountsRead && !accounts.some((a) => String(a.id) === asked)
  const accountID = lapsed ? '' : asked
  const focusID = digits('transaction') ? Number(digits('transaction')) : null
  const merchant = spending ? params.get('merchant') ?? '' : ''
  // The source figure's currency (#1187). Old links omit it and the server
  // answers in the book currency.
  const currency = spending ? params.get('currency') ?? '' : ''
  const categoryID = params.get('category_id') === 'null' ? 'null' : digits('category_id')
  const tag = params.get('tag') ?? ''
  // The subcategories a group budget counts come with the link's category.
  // Picking another category drops them.
  const linkedSubcategories = spending ? params.get('subcategory_ids') ?? '' : ''
  const subcategoryIDs = useMemo(
    () => linkedSubcategories.split(',').map(Number).filter((n) => Number.isInteger(n) && n > 0),
    [linkedSubcategories],
  )

  const usual = scoped || spending ? 'all' : 'month'
  const choice = readChoice(params, usual)
  const period: Period = periodOf(choice, todayISO())
  const from = choice.key === 'all' ? '' : period.from
  const to = choice.key === 'all' ? '' : dayBefore(period.to)
  const setPeriod = (next: PeriodChoice) => {
    if (!scoped && user != null) keepSharedTime(user, next)
    setParams((now) => writeChoice(now, next, usual))
  }

  // The search box is ahead of the address while the user types.
  const search = params.get('search') ?? ''
  const [typed, setTyped] = useState<{ text: string; seen: string; sent: string | null }>({ text: search, seen: search, sent: null })
  // The address changed: by what was typed here, or by something else.
  if (search !== typed.seen) setTyped({ text: search === typed.sent ? typed.text : search, seen: search, sent: null })
  const latest = useRef(change)
  useLayoutEffect(() => { latest.current = change }, [change])
  const waiting = useRef<number>(undefined)
  useEffect(() => () => window.clearTimeout(waiting.current), [])
  const setSearchInput = (text: string) => {
    setTyped((now) => ({ ...now, text }))
    window.clearTimeout(waiting.current)
    waiting.current = window.setTimeout(() => {
      setTyped((now) => ({ ...now, sent: text }))
      latest.current({ search: text })
    }, SEARCH_DELAY)
  }

  useEffect(() => { if (lapsed) change({ account_id: '' }) }, [lapsed, change])

  const account = accountID ? accounts.find((a) => String(a.id) === accountID) ?? null : null
  const groupTrades = !spending && (!accountID || (account != null && isBrokerage(account)))
  useEffect(() => {
    apply({
      account_id: accountID === '' ? undefined : Number(accountID),
      transaction_id: focusID ?? undefined,
      group_trades: groupTrades || undefined,
      category_id: categoryID === '' ? undefined : categoryID === 'null' ? null : Number(categoryID),
      from: from || undefined,
      to: to || undefined,
      search: search || undefined,
      tag: tag || undefined,
      spending: spending || undefined,
      merchant: merchant || undefined,
      subcategory_ids: subcategoryIDs.length ? subcategoryIDs : undefined,
      currency: currency || undefined,
    })
  }, [apply, accountID, focusID, groupTrades, categoryID, subcategoryIDs, from, to, search, tag, spending, merchant, currency])

  const nameOf = (id: string | number) => categories.find((c) => String(c.id) === String(id))?.name
  const subcategoryNames = subcategoryIDs.map((id) => nameOf(id) ?? `#${id}`).join(', ')
  const setAccountID = (id: string) => change({ account_id: id })
  const setCategoryID = (id: string) => change({ category_id: id, subcategory_ids: '' })
  const setTag = (next: string) => change({ tag: next })
  const clearFocus = () => change({ transaction: '' })
  // What is applied besides the search, each with a way to remove it.
  const chips = [
    { key: 'account', on: accountID !== '', text: `Account: ${account?.name ?? accountID}`, clear: () => setAccountID('') },
    {
      key: 'category', on: categoryID !== '', clear: () => setCategoryID(''),
      text: `Category: ${categoryID === 'null' ? 'Uncategorized' : nameOf(categoryID) ?? categoryID}${subcategoryNames ? ` + ${subcategoryNames}` : ''}`,
    },
    { key: 'tag', on: tag !== '', text: `Tag: ${tag}`, clear: () => setTag('') },
    { key: 'transaction', on: focusID != null, text: `Transaction #${focusID}`, clear: clearFocus },
  ].filter((chip) => chip.on)

  const spendingLabel = merchant || (
    categoryID === 'null' ? 'Uncategorized'
      : categoryID === '' ? 'All categories'
        : `${nameOf(categoryID) ?? 'Category'}${subcategoryNames ? ` (incl. ${subcategoryNames})` : ''}`
  )

  return {
    account, accountID, setAccountID,
    categoryID, setCategoryID,
    choice, period, setPeriod, from, to,
    tag, setTag,
    searchInput: typed.text, setSearchInput,
    focusID, clearFocus,
    trade: Number(digits('trade')) || undefined,
    // Another filter that is set at the same time keeps.
    selectTrade: (id?: number) => change({ trade: id ? String(id) : '' }),
    spending, spendingLabel,
    exitSpending: () => change({
      spending: '', merchant: '', category_id: '', subcategory_ids: '', currency: '', period: '', from: '', to: '',
    }),
    chips,
    active: chips.length > 0 || typed.text !== '',
    clear: () => {
      window.clearTimeout(waiting.current)
      setTyped((now) => ({ ...now, text: '', sent: '' }))
      change({
        account_id: '', transaction: '', category_id: '', subcategory_ids: '', search: '', tag: '',
        ...(scoped || spending ? { period: '', from: '', to: '' } : {}),
      })
    },
  }
}
