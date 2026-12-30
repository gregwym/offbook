import { useCallback, useEffect, useState } from 'react'
import { createLoanTerm, deleteLoanTerm, getLoan, updateLoanTerm } from '../../api/loans'
import { DateDisplay } from '../DateDisplay'
import { errMsg } from '../../lib/errors'
import { LoanBalanceCard } from './LoanBalanceCard'
import { LoanDisclosure } from './LoanDisclosure'
import { LoanPaymentsCard } from './LoanPaymentsCard'
import { LoanScheduleSection } from './LoanScheduleSection'
import { LoanSummaryCard } from './LoanSummaryCard'
import { LoanTermsSection } from './LoanTermsSection'
import { scheduleSummary } from './loanFormat'
import type { Account } from '../../types/account'
import type { LoanTermData, LoanTermInput, LoanView } from '../../types/loan'

export function LoanPanel({ account, version, onChanged }: { account: Account; version: number; onChanged?: () => void }) {
  const [view, setView] = useState<LoanView | null>(null)
  const [loadError, setLoadError] = useState<string | null>(null)
  const [reload, setReload] = useState(0)
  const [scheduleOpen, setScheduleOpen] = useState(false)
  const [termsOpen, setTermsOpen] = useState(false)
  const [editingTerm, setEditingTerm] = useState<LoanTermData | 'new' | null>(null)
  const [termError, setTermError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const refresh = useCallback(() => {
    setReload((n) => n + 1)
    onChanged?.()
  }, [onChanged])

  useEffect(() => {
    let active = true
    getLoan(account.id)
      .then((v) => { if (active) { setView(v); setLoadError(null) } })
      .catch((err) => { if (active) setLoadError(errMsg(err)) })
    return () => { active = false }
  }, [account.id, reload, version])

  const openTermsWithNew = () => {
    setTermsOpen(true)
    setTermError(null)
    setEditingTerm('new')
  }

  async function saveTerm(input: LoanTermInput) {
    setBusy(true)
    setTermError(null)
    try {
      if (editingTerm && editingTerm !== 'new') await updateLoanTerm(account.id, editingTerm.id!, input)
      else await createLoanTerm(account.id, input)
      setEditingTerm(null)
      refresh()
    } catch (err) {
      setTermError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  async function removeTerm(id: number) {
    if (!window.confirm('Delete this term? The terms will be worked out again from the remaining rows.')) return
    setBusy(true)
    setTermError(null)
    try {
      await deleteLoanTerm(account.id, id)
      if (editingTerm && editingTerm !== 'new' && editingTerm.id === id) setEditingTerm(null)
      refresh()
    } catch (err) {
      setTermError(errMsg(err))
    } finally {
      setBusy(false)
    }
  }

  if (loadError && !view) {
    return (
      <section className="card card-pad mb-4" aria-label="Loan">
        <div role="alert" className="note note-error">Could not load loan details. <button type="button" className="underline" onClick={refresh}>Try again</button></div>
      </section>
    )
  }
  if (!view) {
    return <section className="card card-pad mb-4" aria-label="Loan"><p role="status" className="text-sub">Loading loan terms…</p></section>
  }

  const currency = view.currency || account.currency
  const lastChanged = [...view.terms_history].map((d) => d.effective_on).sort().at(-1)
    ?? [...view.term_rows].map((r) => r.effective_on).sort().at(-1)
  const termsSummary = lastChanged ? <>Last changed <DateDisplay value={lastChanged} /></> : 'No terms yet'
  const scheduleRight = view.projection.paid_off ? 'Paid off' : scheduleSummary(view.projection.schedule)

  return (
    <div className="space-y-4">
      <LoanSummaryCard view={view} currency={currency} onFillTerms={openTermsWithNew} />
      <LoanBalanceCard accountId={account.id} view={view} currency={currency} onFillTerms={openTermsWithNew} />
      <LoanPaymentsCard accountId={account.id} view={view} currency={currency} onChanged={refresh} />
      <section className="card px-4 md:px-5" aria-label="Loan schedule and terms">
        <LoanDisclosure id="loan-payment-schedule" title="Payment schedule" summary={scheduleRight} open={scheduleOpen} onToggle={() => setScheduleOpen((v) => !v)}>
          <LoanScheduleSection projection={view.projection} currency={currency} onFillTerms={openTermsWithNew} />
        </LoanDisclosure>
        <LoanDisclosure id="loan-terms" title="Loan terms" summary={termsSummary} open={termsOpen} onToggle={() => setTermsOpen((v) => !v)}>
          <LoanTermsSection
            view={view}
            currency={currency}
            editing={editingTerm}
            busy={busy}
            error={termError}
            onAdd={() => { setTermError(null); setEditingTerm('new') }}
            onEdit={(row) => { setTermError(null); setEditingTerm(row) }}
            onCancel={() => { setEditingTerm(null); setTermError(null) }}
            onSave={(input) => void saveTerm(input)}
            onDelete={(id) => void removeTerm(id)}
          />
        </LoanDisclosure>
      </section>
    </div>
  )
}
