import { useCallback, useEffect, useState } from 'react'
import { House } from 'lucide-react'
import { Link } from 'react-router-dom'
import { createLoanTerm, deleteLoanTerm, getLoan, updateLoanTerm } from '../../api/loans'
import { useAnswer } from '../../hooks/useAnswer'
import { DateDisplay } from '../DateDisplay'
import { StaleNote } from '../StaleNote'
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
  const answer = useAnswer<LoanView>(`personal/account/${account.id}/loan`, () => getLoan(account.id))
  const { data: view, error: loadError, reload } = answer
  const [scheduleOpen, setScheduleOpen] = useState(false)
  const [termsOpen, setTermsOpen] = useState(false)
  const [editingTerm, setEditingTerm] = useState<LoanTermData | 'new' | null>(null)
  const [termError, setTermError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)

  const refresh = useCallback(() => {
    void reload()
    onChanged?.()
  }, [reload, onChanged])

  useEffect(() => { void reload() }, [reload, version])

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

  if (loadError != null && !view) {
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

  const linkedAsset = view.fixed_asset
  return (
    <div className="space-y-4">
      <StaleNote answers={[answer]} retry={() => void reload()} />
      {linkedAsset && (
        <section className="card card-pad flex flex-wrap items-center gap-x-2 gap-y-1 text-sm" aria-label="Asset this loan paid for">
          <House size={16} aria-hidden="true" className="shrink-0 text-sub" />
          <span className="text-sub">Paid for</span>
          {linkedAsset.hidden ? (
            <span className="font-semibold text-ink">
              {linkedAsset.name} <span className="badge ml-1">Hidden</span>
            </span>
          ) : (
            <Link to={`/accounts/${linkedAsset.id}`} className="link font-semibold">{linkedAsset.name}</Link>
          )}
        </section>
      )}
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
