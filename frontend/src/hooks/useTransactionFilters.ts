import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useLocation, useSearchParams } from 'react-router-dom'
import type { TransactionListFilter } from '../api/transactions'
import { isBrokerage } from '../lib/accountActions'
import type { Account } from '../types/account'
import type { Category } from '../types/category'
import { useDebounce } from './useDebounce'

export type TransactionFilters = ReturnType<typeof useTransactionFilters>

// useTransactionFilters owns what the transaction list is narrowed to and
// passes it to the store. The account, one linked transaction and a
// spending drill-down live in the URL, so a reload or a shared link keeps them. The store remembers the rest between visits. A list that belongs to one
// account or asset (`scoped`) leaves the account out of both.
export function useTransactionFilters({ scoped, accounts, accountsRead, categories, remembered, apply }: {
  scoped: boolean
  accounts: Account[]
  // The list of accounts is today's.
  accountsRead: boolean
  categories: Category[]
  remembered: TransactionListFilter
  apply: (filter: TransactionListFilter) => void
}) {
  const [params, setParams] = useSearchParams()
  // The entry also holds the way back to where the list was opened from.
  const { state } = useLocation()
  // An empty value removes the parameter. Without a change the entry stays the
  // same one, so its scroll position is still known.
  const setURL = useCallback((changes: Record<string, string>) => {
    const next = new URLSearchParams(params)
    for (const [key, value] of Object.entries(changes)) {
      if (value) next.set(key, value)
      else next.delete(key)
    }
    if (next.toString() !== params.toString()) setParams(next, { replace: true, state })
  }, [params, setParams, state])

  const digits = (key: string) => {
    const value = params.get(key) ?? ''
    return /^\d+$/.test(value) ? value : ''
  }
  const asked = scoped ? '' : digits('account_id')
  // An account that is no longer listed, such as a hidden one, narrows nothing.
  const lapsed = asked !== '' && accountsRead && !accounts.some((a) => String(a.id) === asked)
  const accountID = lapsed ? '' : asked
  const focusID = digits('transaction') ? Number(digits('transaction')) : null
  // Lists only the rows the spending figures count, with their total: the
  // number the user clicked on Insights or Budgets.
  const spending = !scoped && params.get('spending') === '1'
  const merchant = spending ? params.get('merchant') ?? '' : ''
  // The source figure's currency (#1187). Old links omit it and the server
  // answers in the book currency.
  const currency = spending ? params.get('currency') ?? '' : ''

  // A drill-down link brings its own category and dates. Found again, the list
  // has what the user made of them.
  const [initial] = useState(() => spending && !remembered.spending
    ? { category: params.get('category_id') ?? '', from: params.get('from') ?? '', to: params.get('to') ?? '', search: '', tag: '' }
    : {
        category: remembered.category_id === undefined ? '' : String(remembered.category_id),
        from: remembered.from ?? '', to: remembered.to ?? '', search: remembered.search ?? '', tag: remembered.tag ?? '',
      })
  const [categoryID, setCategoryID] = useState(initial.category)
  const [from, setFrom] = useState(initial.from)
  const [to, setTo] = useState(initial.to)
  const [searchInput, setSearchInput] = useState(initial.search)
  const [tag, setTag] = useState(initial.tag)
  const search = useDebounce(searchInput, 300)
  // The subcategories a group budget counts come with the link's category.
  // Picking another category drops them.
  const [linkedSubcategories] = useState(() => remembered.spending ? remembered.subcategory_ids ?? [] : spending
    ? (params.get('subcategory_ids') ?? '').split(',').map(Number).filter((n) => Number.isInteger(n) && n > 0)
    : [])
  const subcategoryIDs = useMemo(
    () => (categoryID !== '' && categoryID === initial.category ? linkedSubcategories : []),
    [categoryID, initial, linkedSubcategories],
  )

  const setAccountID = useCallback((id: string) => setURL({ account_id: id }), [setURL])
  useEffect(() => { if (lapsed) setAccountID('') }, [lapsed, setAccountID])
  useEffect(() => {
    if (!scoped && !spending && !params.has('account_id') && remembered.account_id != null) {
      setAccountID(String(remembered.account_id))
    }
    // Mount only: restore once, then the URL is the source of truth.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])
  useEffect(() => {
    if (spending) setURL({ category_id: categoryID, subcategory_ids: subcategoryIDs.join(','), from, to })
  }, [spending, categoryID, subcategoryIDs, from, to, setURL])
  // Clear the drill-down's category and dates once the URL has left it. Doing
  // it earlier would let the effect above write the old URL back.
  const wasSpending = useRef(spending)
  useEffect(() => {
    if (wasSpending.current && !spending) {
      setCategoryID('')
      setFrom('')
      setTo('')
    }
    wasSpending.current = spending
  }, [spending])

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
      subcategory_ids: spending && subcategoryIDs.length ? subcategoryIDs : undefined,
      currency: currency || undefined,
    })
  }, [apply, accountID, focusID, groupTrades, categoryID, subcategoryIDs, from, to, search, tag, spending, merchant, currency])

  const nameOf = (id: string | number) => categories.find((c) => String(c.id) === String(id))?.name
  const subcategoryNames = subcategoryIDs.map((id) => nameOf(id) ?? `#${id}`).join(', ')
  const clearFocus = () => setURL({ transaction: '' })
  // What is applied besides the search, each with a way to remove it.
  const chips = [
    { key: 'account', on: accountID !== '', text: `Account: ${account?.name ?? accountID}`, clear: () => setAccountID('') },
    {
      key: 'category', on: categoryID !== '', clear: () => setCategoryID(''),
      text: `Category: ${categoryID === 'null' ? 'Uncategorized' : nameOf(categoryID) ?? categoryID}${subcategoryNames ? ` + ${subcategoryNames}` : ''}`,
    },
    { key: 'from', on: from !== '', text: `From: ${from}`, clear: () => setFrom('') },
    { key: 'to', on: to !== '', text: `To: ${to}`, clear: () => setTo('') },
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
    from, setFrom,
    to, setTo,
    tag, setTag,
    searchInput, setSearchInput,
    focusID, clearFocus,
    trade: Number(digits('trade')) || undefined,
    selectTrade: (id?: number) => setURL({ trade: id ? String(id) : '' }),
    spending, spendingLabel,
    exitSpending: () => setURL({ spending: '', merchant: '', category_id: '', subcategory_ids: '', currency: '', from: '', to: '' }),
    chips,
    active: chips.length > 0 || searchInput !== '',
    clear: () => {
      setURL({ account_id: '', transaction: '' })
      setCategoryID('')
      setFrom('')
      setTo('')
      setSearchInput('')
      setTag('')
    },
  }
}
