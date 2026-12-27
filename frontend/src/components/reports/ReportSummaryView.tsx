import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { PartialBadge } from '../PartialBadge'
import { num } from '../../lib/money'
import { breakdownRows, groupByLabel, type ReportChart, type ReportTab } from '../../lib/reports'
import type { ReportOptions, ReportSummary } from '../../types/reports'
import { SCOPE_HOUSEHOLD, type Scope } from '../../types/scope'
import { CashFlowReport } from './CashFlowReport'

const TAB_TITLE: Record<ReportTab, string> = { 'cash-flow': 'Cash flow', spending: 'Spending', income: 'Income' }
const TAB_EMPTY: Record<ReportTab, string> = { 'cash-flow': 'transactions', spending: 'spending', income: 'income' }

// ReportSummaryView shows the figures of one report write: totals, partial
// status, the group breakdown for the current tab, coverage and the distinct
// empty states. Charts and drill-down build on this same summary in later
// batches.
export function ReportSummaryView({ scope, report, tab, options, chart, hasFilters, onClearFilters, onChartChange, onExploreTab }: {
  scope: Scope
  report: ReportSummary
  tab: ReportTab
  options: ReportOptions | null
  chart: ReportChart
  hasFilters: boolean
  onClearFilters: () => void
  onChartChange: (chart: ReportChart) => void
  onExploreTab: (tab: ReportTab) => void
}) {
  const personal = scope !== SCOPE_HOUSEHOLD
  const missing = report.missing ?? []
  const partial = !report.complete || missing.length > 0
  const currency = report.currency
  const sharedEmpty = scope === SCOPE_HOUSEHOLD && report.history_from == null && report.flows_from == null
  const sharedNoFlows = scope === SCOPE_HOUSEHOLD && !sharedEmpty && report.flows_from == null
  const groupBy = report.group_by
  const rows = breakdownRows(report, tab)
  // Empty states follow the current tab: a summary with only the other
  // direction's flows has no rows for this tab and is reported as no match.
  const noRows = rows.length === 0
  const noPriced = personal && noRows && missing.length > 0
  const noMatching = noRows && missing.length === 0 && !sharedEmpty && !sharedNoFlows
  const cashFlow = tab === 'cash-flow'
  const showShare = !cashFlow && report.complete && missing.length === 0 && rows.some((row) => row.share != null)
  const heading = `${TAB_TITLE[tab]} by ${groupByLabel(groupBy).toLowerCase()}`

  return (
    <>
      {partial && (
        <div role="status" className="note note-warn mt-3">
          <div className="flex flex-wrap items-center gap-2">
            <PartialBadge label="Partial" title="Partial totals. Some transactions had no exchange rate on their date." />
            <span>
              {personal && missing.length > 0
                ? `No exchange rate for ${missing.reduce((count, item) => count + (item.count ?? 1), 0)} transaction${missing.reduce((count, item) => count + (item.count ?? 1), 0) === 1 ? '' : 's'}.`
                : 'Totals leave out transactions without an exchange rate on their date.'}
            </span>
          </div>
          {personal && missing.length > 0 && (
            <ul aria-label="Excluded original amounts" className="mt-2 space-y-1">
              {missing.map((item) => (
                <li key={item.currency} className="flex flex-wrap items-center gap-x-2 text-xs">
                  <span className="font-medium text-body">{item.currency}</span>
                  {num(item.spending) !== 0 && (
                    <span>Spending <AmountDisplay amount={item.spending} currency={item.currency} /></span>
                  )}
                  {num(item.income) !== 0 && (
                    <span>Income <AmountDisplay amount={item.income} currency={item.currency} /></span>
                  )}
                  {item.count != null && <span>· {item.count} {item.count === 1 ? 'transaction' : 'transactions'}</span>}
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {sharedEmpty ? (
        <section aria-label="No shared transactions" className="card empty mt-4">
          <h2 className="card-title">No shared transactions</h2>
          <p className="mt-1">Balances alone cannot show cash flow.</p>
          <CoverageNotes report={report} />
        </section>
      ) : sharedNoFlows ? (
        <section aria-label="No shared income or spending" className="card empty mt-4">
          <h2 className="card-title">No shared income or spending</h2>
          <p className="mt-1">Shared transfers and zero rows are not cash flow.</p>
          <CoverageNotes report={report} />
        </section>
      ) : noPriced ? (
        <section aria-label="No priced transactions" className="card empty mt-4">
          <h2 className="card-title">No priced transactions</h2>
          <p className="mt-1">No exchange rate was found for these transactions. Try another date range.</p>
          <CoverageNotes report={report} />
        </section>
      ) : noMatching ? (
        <section aria-label="No matching transactions" className="card empty mt-4">
          <h2 className="card-title">No matching {TAB_EMPTY[tab]}</h2>
          <p className="mt-1">Try another date range{hasFilters ? ' or clear your filters' : ''}.</p>
          <CoverageNotes report={report} />
          {hasFilters && <button type="button" className="btn mt-4" onClick={onClearFilters}>Clear filters</button>}
        </section>
      ) : cashFlow ? (
        <>
          <CashFlowReport
            scope={scope}
            report={report}
            options={options}
            chart={chart}
            onChartChange={onChartChange}
            onExploreTab={onExploreTab}
            hasFilters={hasFilters}
            onClearFilters={onClearFilters}
          />
          <CoverageNotes report={report} />
        </>
      ) : (
        <>
          <dl aria-label="Report totals" className="mt-4 grid grid-cols-3 gap-3 border-b border-line pb-4">
            <div className="min-w-0">
              <dt className="flex items-center gap-1.5 text-xs text-sub"><span className="dot" style={{ background: 'var(--color-income)' }} aria-hidden="true" />Income</dt>
              <dd className="mt-0.5 text-lg font-semibold tracking-[-0.035em] text-ink md:text-xl">
                <AmountDisplay amount={report.income} currency={currency} />
              </dd>
            </div>
            <div className="min-w-0">
              <dt className="flex items-center gap-1.5 text-xs text-sub"><span className="dot" style={{ background: 'var(--color-chart)' }} aria-hidden="true" />Spending</dt>
              <dd className="mt-0.5 text-lg font-semibold tracking-[-0.035em] text-ink md:text-xl">
                <AmountDisplay amount={report.spending} currency={currency} />
              </dd>
            </div>
            <div className="min-w-0">
              <dt className="text-xs text-sub">{personal ? 'Net' : 'Shared net'}</dt>
              <dd className="mt-0.5 text-lg font-semibold tracking-[-0.035em] text-ink md:text-xl">
                <AmountDisplay amount={report.net} currency={currency} showPlus />
              </dd>
            </div>
          </dl>

          <section aria-label="Report breakdown" className="card card-pad mt-4">
            <div className="flex flex-wrap items-baseline justify-between gap-2">
              <h2 className="card-title">{heading}</h2>
              {personal && report.count != null && (
                <span className="text-xs text-sub">{report.count} {report.count === 1 ? 'transaction' : 'transactions'}</span>
              )}
            </div>
            <div className="table-scroll mt-3">
              <table className="w-full whitespace-nowrap text-[0.8125rem]">
                <caption className="sr-only">{heading}</caption>
                <thead>
                  <tr className="text-xs text-sub">
                    <th scope="col" className="pb-2 text-left font-medium">{groupByLabel(groupBy)}</th>
                    {cashFlow ? (
                      <>
                        <th scope="col" className="pb-2 pl-4 text-right font-medium">Income</th>
                        <th scope="col" className="pb-2 pl-4 text-right font-medium">Spending</th>
                        <th scope="col" className="pb-2 pl-4 text-right font-medium">Net</th>
                      </>
                    ) : (
                      <th scope="col" className="pb-2 pl-4 text-right font-medium">{TAB_TITLE[tab]}</th>
                    )}
                    {showShare && <th scope="col" className="pb-2 pl-4 text-right font-medium">Share</th>}
                  </tr>
                </thead>
                <tbody>
                  {rows.map((row) => (
                    <tr key={row.key} className="border-t border-line">
                      <th scope="row" className="py-2 text-left font-normal text-body">
                        {row.color && <span className="dot mr-2" style={{ background: row.color }} aria-hidden="true" />}
                        {row.name}
                      </th>
                      {cashFlow ? (
                        <>
                          <td className="py-2 pl-4 text-right"><AmountDisplay amount={row.income} currency={currency} /></td>
                          <td className="py-2 pl-4 text-right"><AmountDisplay amount={row.spending} currency={currency} /></td>
                          <td className="py-2 pl-4 text-right text-ink"><AmountDisplay amount={row.net} currency={currency} showPlus /></td>
                        </>
                      ) : (
                        <td className="py-2 pl-4 text-right font-medium text-ink"><AmountDisplay amount={row.amount} currency={currency} /></td>
                      )}
                      {showShare && <td className="py-2 pl-4 text-right text-sub">{row.share ?? '—'}</td>}
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
            <CoverageNotes report={report} />
          </section>
        </>
      )}
    </>
  )
}

// CoverageNotes tells when the chosen range starts before the first known
// flow (or any ledger history), both with rows and on empty results.
function CoverageNotes({ report }: { report: ReportSummary }) {
  const flows = report.flows_from && report.flows_from > report.from ? report.flows_from : null
  const history = report.history_from && report.history_from > report.from && report.history_from !== report.flows_from
    ? report.history_from
    : null
  if (!flows && !history) return null
  return (
    <div className="mt-1 text-xs text-sub">
      {flows && <p className="mt-1">History starts <DateDisplay value={flows} />.</p>}
      {history && <p className="mt-1">Ledger history starts <DateDisplay value={history} />.</p>}
    </div>
  )
}


