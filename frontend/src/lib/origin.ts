import { useLocation } from 'react-router-dom'

// Origin is the page a link was followed from, and how many steps back it is.
// It travels in the history entry, so a reload keeps it.
export type Origin = { path: string; label: string; steps: number }

const PAGES: [RegExp, string][] = [
  [/^\/(h\/)?insights$/, 'Insights'],
  [/^\/(h\/)?reports$/, 'Reports'],
  [/^\/(h\/)?budgets$/, 'Budgets'],
  [/^\/(h\/)?investments$/, 'Investments'],
  [/^\/transactions$/, 'Transactions'],
  [/^\/accounts$/, 'Accounts'],
  [/^\/accounts\/\d+$/, 'Account'],
  [/^\/accounts\/\d+\/transactions$/, 'Account'],
  [/^\/accounts\/\d+\/holdings\/\d+$/, 'Holding'],
  [/^\/accounts\/\d+\/holdings$/, 'Holdings'],
  [/^\/accounts\/\d+\/reconciliation$/, 'Reconciliation'],
]

// useOriginState is what a link to a detail carries, so the page it opens can
// lead back to this one.
export function useOriginState(): { origin: Origin } | undefined {
  const { pathname, search } = useLocation()
  const label = PAGES.find(([path]) => path.test(pathname))?.[1]
  return label ? { origin: { path: pathname + search, label, steps: 1 } } : undefined
}

export function useOrigin(): Origin | null {
  const { state } = useLocation()
  return (state as { origin?: Origin } | null)?.origin ?? null
}

// useTabState is what a link to a tab of the same page carries. The origin is
// then one step further back, except from the tab that is already open: that
// link replaces its own history entry.
export function useTabState(): (to: string) => { origin: Origin } | undefined {
  const origin = useOrigin()
  const { pathname, search, hash } = useLocation()
  return (to) => origin ? { origin: { ...origin, steps: origin.steps + (to === pathname + search + hash ? 0 : 1) } } : undefined
}
