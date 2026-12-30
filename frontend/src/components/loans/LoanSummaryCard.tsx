import { AmountDisplay } from '../AmountDisplay'
import { DateDisplay } from '../DateDisplay'
import { Stat, Stats } from '../Stats'
import type { ReactNode } from 'react'
import { formatRate, missingKinds, missingLabel, monthYear, nextPayment, payoffNotes, positiveMoney } from './loanFormat'
import type { LoanView } from '../../types/loan'

function FillButton({ onClick, children = 'Fill in terms' }: { onClick: () => void; children?: ReactNode }) {
  return <button type="button" className="btn btn-sm mt-2 font-normal" onClick={onClick}>{children}</button>
}

export function LoanSummaryCard({ view, currency, onFillTerms }: { view: LoanView; currency: string; onFillTerms: () => void }) {
  const t = view.current_terms
  const proj = view.projection
  const kinds = missingKinds(proj.missing)
  const next = nextPayment(view)
  const paidOff = proj.paid_off === true
  const hasPayoff = !paidOff && Boolean(proj.payoff_date)
  const statusLabel = missingLabel(kinds)
  const notes = payoffNotes(view)
  const escrow = positiveMoney(t.escrow)
  const rateType = t.rate_type ? t.rate_type.charAt(0).toUpperCase() + t.rate_type.slice(1) : undefined

  const payoffValue = paidOff ? 'Paid off'
    : hasPayoff ? monthYear(proj.payoff_date)
      : kinds.any ? statusLabel
        : 'No payoff yet'
  const payoffSub = paidOff ? 'No balance left'
    : hasPayoff ? notes.join(' · ')
      : kinds.any ? 'Payoff cannot be worked out yet' : 'Add terms or a balance to see it'

  const interestValue = paidOff ? <AmountDisplay amount="0" currency={currency} />
    : hasPayoff ? <AmountDisplay amount={proj.remaining_interest} currency={currency} />
      : kinds.any ? statusLabel : 'Not set'
  const interestSub = paidOff ? 'Nothing left' : hasPayoff ? 'Until payoff' : kinds.any ? 'Interest left cannot be worked out yet' : 'Add terms to see it'
  const payoffFill = !paidOff && !hasPayoff
  const interestFill = !paidOff && !hasPayoff
  const nextFill = next.fill === true

  return (
    <section className="card card-pad" aria-label="Loan overview">
      <Stats label="Loan summary">
        <Stat label={<>Next payment{next.date && <> · <DateDisplay value={next.date} /></>}</>}>
          {next.state === 'paid-off' ? (
            <div>
              <div>Paid off</div>
              <div className="text-xs font-normal text-sub">{next.message}</div>
            </div>
          ) : next.total ? (
            <div>
              <div><AmountDisplay amount={next.total} currency={currency} /></div>
              {next.combined ? (
                <ul className="mt-1 space-y-0.5 text-xs font-normal tracking-normal text-sub">
                  {t.principal_and_interest && <li><AmountDisplay amount={t.principal_and_interest} currency={currency} /> principal and interest</li>}
                  {escrow && <li><AmountDisplay amount={escrow} currency={currency} /> escrow</li>}
                </ul>
              ) : (
                <ul className="mt-1 space-y-0.5 text-xs font-normal tracking-normal text-sub">
                  <li><AmountDisplay amount={next.principal} currency={currency} /> principal</li>
                  <li><AmountDisplay amount={next.interest} currency={currency} /> interest</li>
                  {next.escrow && <li><AmountDisplay amount={next.escrow} currency={currency} /> escrow</li>}
                </ul>
              )}
              {next.note && <div className="mt-1 text-xs font-normal tracking-normal text-sub">{next.note}</div>}
            </div>
          ) : (
            <div>
              <div>{next.state === 'missing-payment' ? 'Missing monthly payment' : next.state === 'line-of-credit' ? 'No fixed payment' : next.state === 'missing-rate' ? 'Missing interest rate' : 'No payment scheduled'}</div>
              <div className="text-xs font-normal text-sub">{next.message ?? 'Add terms to see the next payment'}</div>
              {next.note && <div className="text-xs font-normal tracking-normal text-sub">{next.note}</div>}
              {nextFill && <FillButton onClick={onFillTerms} />}
            </div>
          )}
        </Stat>

        <Stat label="Interest rate">
          {t.rate ? (
            <div>
              <div>{formatRate(t.rate)}</div>
              {rateType && <div className="text-xs font-normal text-sub">{rateType}</div>}
              {t.rate_type === 'variable' && t.rate_changes_on && (
                <div className="text-xs font-normal text-sub">May change <DateDisplay value={t.rate_changes_on} /></div>
              )}
            </div>
          ) : paidOff ? (
            <div>
              <div>Not set</div>
              <div className="text-xs font-normal text-sub">Not needed — loan is paid off</div>
            </div>
          ) : (
            <div>
              <div>Not set</div>
              <div className="text-xs font-normal text-sub">Add the interest rate to see payoff</div>
              <FillButton onClick={onFillTerms} />
            </div>
          )}
        </Stat>

        <Stat label="Payoff">
          <div>
            <div>{payoffValue}</div>
            <div className="text-xs font-normal text-sub">{payoffSub}</div>
            {payoffFill && <FillButton onClick={onFillTerms} />}
          </div>
        </Stat>

        <Stat label="Interest left">
          <div>
            <div>{interestValue}</div>
            <div className="text-xs font-normal text-sub">{interestSub}</div>
            {interestFill && <FillButton onClick={onFillTerms} />}
          </div>
        </Stat>
      </Stats>
      {proj.note && <p role="status" className="note note-warn mt-3">{proj.note}</p>}
      {!proj.note && kinds.aboveInterest && (
        <p role="status" className="note note-warn mt-3">The monthly payment does not cover the interest, so the payoff date cannot be worked out.</p>
      )}
    </section>
  )
}
