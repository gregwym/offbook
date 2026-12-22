import { AccountBalance } from '../AccountBalance'
import { TimeAgo } from '../TimeAgo'
import { reportedBy, reportedSubject } from '../../lib/balanceSource'
import { formatReportedDay, reportedLine } from '../../lib/reportedBalance'
import type { Account } from '../../types/account'

// ReportedProvenance is the line under an account's balance naming its
// latest balance report (#673). A past-dated report, or one the balance has
// since moved from, says what was reported rather than stamping a date on
// today's figure.
export function ReportedProvenance({ account: a }: { account: Account }) {
  const line = reportedLine(a)
  if (line.kind === 'none') return null
  if (line.kind === 'when' && a.card_balance && a.last_observed_balance != null) {
    return <div className="mt-0.5 text-xs text-gray-500">Bank reported <AccountBalance liability balance={a.last_observed_balance} currency={a.currency} /> <TimeAgo when={line.at} /></div>
  }
  if (line.kind === 'when') {
    return (
      <div className="mt-0.5 text-xs text-gray-500">
        {a.holdings_notice ? 'Partial report' : 'Reported'} <TimeAgo when={line.at} /> {reportedBy(a.last_observed_source)}
      </div>
    )
  }
  return (
    <div className="mt-0.5 text-xs text-gray-500">
      {reportedSubject(a.last_observed_source)}{' '}
      <AccountBalance accountType={a.account_type} balance={line.amount} currency={a.currency} />{' '}
      {line.day ? <span className="whitespace-nowrap">for {formatReportedDay(line.day)}</span> : <TimeAgo when={line.at} />}
    </div>
  )
}
