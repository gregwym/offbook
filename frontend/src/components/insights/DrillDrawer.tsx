import { useState } from 'react'
import type { InsightsData } from '../../hooks/useScopedInsights'
import type { ReportDetailQuery } from '../../lib/reports'
import { ReportTransactions } from '../reports/ReportTransactions'

// amount is the figure that was pressed. It shows until the rows are read.
export type Drill = { name: string; amount: string | null; query: ReportDetailQuery }

// DrillDrawer lists the transactions behind a household figure. The reader's
// own rows open there; those of other members are read-only.
export function DrillDrawer({ data, drill, onClose, onChanged }: {
  data: InsightsData
  drill: Drill
  onClose: () => void
  onChanged?: () => void
}) {
  const [version, setVersion] = useState(0)
  return (
    <ReportTransactions
      scope={data.scope}
      report={{ currency: data.net_worth_currency ?? 'USD' }}
      query={drill.query}
      version={version}
      name={drill.name}
      amount={drill.amount}
      onClose={onClose}
      onChanged={() => {
        setVersion((n) => n + 1)
        onChanged?.()
      }}
      onFilterTag={onClose}
    />
  )
}
