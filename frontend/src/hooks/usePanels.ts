import { useLocation, useNavigate, useSearchParams } from 'react-router-dom'
import type { PortfolioActivity } from '../types/portfolio'

// PANELS are the details of the Investments page. One can lead to the next.
export const PANELS = ['performance', 'start', 'deposits', 'contributors', 'method', 'coverage', 'allocation', 'group', 'holding', 'income', 'activity', 'entry'] as const
export type Panel = (typeof PANELS)[number]

// What a panel is about. `day` ends its report before the page's does.
export type PanelTarget = { panel: Panel; asset?: number; group?: string; day?: string; kind?: string; from?: string }

// `span` is the first day of the step the panel is about, as `from` is the
// page's own.
const NAMES = { panel: 'panel', asset: 'asset', group: 'group', day: 'day', kind: 'kind', from: 'span' } as const

// Keep identifiers in browser history. Amounts and labels come from the
// current book on each visit, including after sign-out or a sharing change.
type EntryRef = Pick<PortfolioActivity, 'transaction_id' | 'date' | 'account_id' | 'asset_id' | 'kind'>
type State = { depth?: number; entry?: EntryRef; origin?: unknown; direct?: boolean } | null

function reference({ transaction_id, date, account_id, asset_id, kind }: PortfolioActivity): EntryRef {
  return { transaction_id, date, account_id, asset_id, kind }
}

// usePanels keeps the open panel in the address. Every one has its own history
// entry, so the browser's way back leads to the panel before, scrolled as it
// was, and closing leads to the page.
export function usePanels() {
  const [params] = useSearchParams()
  const location = useLocation()
  const navigate = useNavigate()
  const state = location.state as State
  const panel = PANELS.find((p) => p === params.get('panel'))
  // A link to a holding already starts one panel deep. A pasted address
  // has no known page to go back to, so dismiss it in place.
  const depth = state?.depth ?? (panel ? 1 : 0)
  const direct = state?.direct ?? (!!panel && !state?.origin)

  const searchFor = (target: Partial<PanelTarget>) => {
    const next = new URLSearchParams(params)
    for (const name of Object.values(NAMES)) next.delete(name)
    for (const [key, name] of Object.entries(NAMES)) {
      const value = target[key as keyof PanelTarget]
      if (value != null && value !== '') next.set(name, String(value))
    }
    return { search: next.toString() }
  }
  const current: PanelTarget | null = panel ? {
    panel,
    asset: Number(params.get('asset')) || undefined,
    group: params.get('group') ?? undefined,
    day: params.get('day') ?? undefined,
    kind: params.get('kind') ?? undefined,
    from: params.get('span') ?? undefined,
  } : null

  return {
    current,
    entry: state?.entry,
    open: (target: PanelTarget, entry?: PortfolioActivity) => void navigate(searchFor(target), { state: { ...state, direct, depth: depth + 1, entry: entry && reference(entry) } }),
    // change stays on the same panel, such as with another filter.
    change: (target: Partial<PanelTarget>) => void navigate(searchFor({ ...current, ...target }), { replace: true, state }),
    back: depth > 1 ? () => void navigate(-1) : undefined,
    close: () => {
      if (depth > 0 && !direct) void navigate(-depth)
      else void navigate(searchFor({}), { replace: true })
    },
  }
}
export type Panels = ReturnType<typeof usePanels>
