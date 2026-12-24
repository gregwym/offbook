import { useState } from 'react'
import { chooseNew, draftProblem, number, proposals, rowsFor, transactions } from '../../lib/organize'
import { useAuthStore } from '../../store/authStore'
import { ModalShell } from '../ModalShell'
import { NewCategoryDialog } from '../NewCategoryDialog'
import { AnalysisStatus, PreferencesPanel } from './Analysis'
import { CategorySuggestions } from './CategorySuggestions'
import { Impact } from './Impact'
import { NewCategoryEditor } from './NewCategoryEditor'
import { ReviewTable } from './ReviewTable'
import { active, savedText, useOrganize } from './useOrganize'

// Opening the organizer only reads. The owner decides when the model is
// asked. Then: categories (only when a change is suggested), one review list,
// apply. Each question has one place.
const steps = [
  { name: 'Categories', title: 'Confirm new categories' },
  { name: 'Review', title: 'Review transactions' },
  { name: 'Apply', title: 'Apply changes' },
]
const link = 'min-h-10 font-medium text-indigo-700 disabled:text-gray-400'
const primary = 'min-h-10 rounded-lg bg-indigo-600 px-4 py-2 font-medium text-white disabled:bg-gray-200 disabled:text-gray-600'
const bar = 'flex flex-wrap items-center justify-between gap-2 rounded-xl border border-gray-200 px-4 py-2'

export function OrganizeTransactions({ unsettled = 0, onChange, accountName }: {
  // Shown on the button, so that open questions are seen without opening it.
  unsettled?: number
  onChange: () => void
  accountName: (id: number) => string | undefined
}) {
  const user = useAuthStore(s => s.user)
  const isAdmin = user?.is_admin === true
  const o = useOrganize(user?.id ?? 0, onChange)
  const [step, setStep] = useState(0)
  // The row a new category is being added for.
  const [adding, setAdding] = useState<{ key: string, name: string }>()
  const { view, run, draft, busy, saved } = o

  const suggested = view && isAdmin ? proposals(view, draft) : []
  const changes = isAdmin && view?.suggestions || []
  const rows = view ? rowsFor(view, draft, isAdmin) : []
  const selected = rows.filter(r => r.selected.length)
  const count = selected.reduce((n, r) => n + r.selected.length, 0)
  const problem = view ? draftProblem(suggested, view.options) : ''
  const first = suggested.length || changes.length ? 0 : 1
  const current = Math.max(step, first)
  const model = view?.model?.split(' / ').pop() ?? ''
  const working = !!view && !saved && !active(run) && !o.estimate && !o.editing
  const reviewing = working && rows.length > 0
  const opening = !reviewing || current === first
  const addingRow = adding && rows.find(r => r.key === adding.key)

  function open() {
    setStep(0)
    o.start()
  }

  return <>
    <button type="button" disabled={!!busy} className="min-h-10 px-2 text-sm font-medium text-indigo-700 hover:underline" onClick={open}>
      Organize transactions{unsettled > 0 && ` · ${number(unsettled)}`}
    </button>
    {o.open && <ModalShell size="6xl" fullscreen aria-label="Organize transactions">
      <header className="shrink-0 border-b border-gray-200 px-5 pb-3 pt-2">
        <div className="flex items-center justify-between gap-2">
          <h2 className="font-semibold">Organize transactions</h2>
          <button type="button" className="min-h-11 text-sm text-indigo-700" onClick={o.close}>Close</button>
        </div>
        {reviewing && <ol className="flex gap-1.5 text-xs font-medium">
          {steps.map(({ name }, i) => i >= first && <li key={name} aria-current={current === i ? 'step' : undefined}
            className={'grow border-t-4 pt-1 ' + (current >= i ? 'border-indigo-600 text-indigo-700' : 'border-gray-200 text-gray-500')}>
            {current > i ? '✓' : i - first + 1} {name}
          </li>)}
        </ol>}
      </header>
      <div key={reviewing ? current : 'status'} className="min-h-0 flex-1 space-y-4 overflow-y-auto overscroll-contain p-5 text-sm text-gray-700">
        {busy && <p role="status" className="rounded-xl bg-gray-50 p-4">{busy}</p>}
        {o.failure && <div role="alert" className="space-y-2 rounded-xl bg-amber-50 p-4 text-amber-900">
          <p>{o.failure.text}</p>
          <button type="button" disabled={!!busy} className={link} onClick={o.failure.retry}>Try again</button>
        </div>}
        {o.message && <p role="status" className="rounded-xl bg-gray-50 p-4">{o.message}</p>}
        {saved && <>
          <p role="status" className="rounded-xl bg-gray-50 p-4">{savedText(saved, view?.unsettled)}</p>
          {saved.refused.length > 0 && <div role="alert" className="space-y-2 rounded-xl bg-amber-50 p-4 text-amber-900">
            <p className="font-medium">These could not be saved. Your choices are still here.</p>
            <ul className="space-y-1">
              {saved.refused.map(r => <li key={r.merchant} className="break-words"><b>{r.merchant}</b>: {r.reason}</li>)}
            </ul>
          </div>}
          <div className="flex flex-wrap items-center gap-4">
            {saved.receiptId && <button type="button" disabled={!!busy} className={link} onClick={() => void o.undo(saved.receiptId!)}>Undo</button>}
            {!!view?.groups.length && <button type="button" disabled={!!busy} className={link}
              onClick={() => { setStep(1); o.reviewRest() }}>Review the rest</button>}
          </div>
        </>}
        {!saved && run && opening && <AnalysisStatus run={run} busy={!!busy} onPause={() => void o.pause()}
          onContinue={() => void o.analyze()} onDiscard={o.discard} />}
        {(o.estimate || o.editing) && view && <PreferencesPanel model={model} estimate={o.estimate} preferences={view.preferences} rules={view.rules}
          busy={!!busy} onSave={text => void o.savePreferences(text)} onCancel={o.closePanel} />}
        {working && opening && view.model && <section aria-label="Analysis" className={bar}>
          <span className="text-gray-600">{view.pending
            ? `${number(view.pending)} ${view.pending === 1 ? 'merchant' : 'merchants'} not analyzed yet. Nothing is sent to ${model} until you choose.`
            : 'Changed models or categories?'}</span>
          <div className="flex flex-wrap items-center gap-3">
            {view.pending > 0 && <button type="button" disabled={!!busy} className={primary}
              onClick={() => void o.analyze()}>Analyze new merchants</button>}
            <button type="button" disabled={!!busy} className={link} onClick={o.edit}>Preferences</button>
            <button type="button" disabled={!!busy} className={link} onClick={() => void o.offer()}>Re-analyze all merchants</button>
          </div>
        </section>}
        {working && opening && changes.length > 0 && <CategorySuggestions suggestions={changes} onApply={o.accept} onDismiss={o.dismiss} />}
        {working && !rows.length && !changes.length && <p role="status">Nothing to organize.</p>}
        {reviewing && <>
          {(current > 0 || suggested.length > 0) && <h3 className="text-xl font-semibold text-gray-900">{steps[current].title}</h3>}
          {current === 0 && suggested.map(p => <NewCategoryEditor key={p.key} proposal={p} options={view.options}
            onChange={next => o.change({ ...draft, created: { ...draft.created, [p.key]: next } })} />)}
          {current === 1 && <ReviewTable rows={rows} options={view.options} proposals={suggested} draft={draft} busy={!!busy} accountName={accountName}
            onChange={o.change} onNew={isAdmin ? (key, name) => setAdding({ key, name }) : undefined} />}
          {current === 2 && <Impact rows={selected} options={view.options} unsettled={view.unsettled} />}
        </>}
      </div>
      {reviewing && <footer className="shrink-0 border-t border-gray-200 p-4 text-sm">
        {current === 0 && problem && <p role="alert" className="mb-2 text-red-700">{problem}</p>}
        <div className="flex flex-wrap items-center justify-between gap-2">
          {current > first && <button type="button" disabled={!!busy} className="min-h-11 px-2 text-indigo-700" onClick={() => setStep(current - 1)}>Back</button>}
          <div className="ml-auto flex flex-wrap items-center justify-end gap-3">
            {current === 1 && <span className="text-xs text-gray-600">
              {number(selected.length)} {selected.length === 1 ? 'merchant' : 'merchants'} · {transactions(count)} selected
            </span>}
            <button key={current} type="button" disabled={!!busy || current === 0 && !!problem || current > 0 && !count} className={primary + ' min-h-11'}
              onClick={() => current === 2 ? void o.apply(selected) : setStep(current + 1)}>
              {current === 2 ? 'Apply to ' + transactions(count) : current === 1 && !count ? 'Nothing selected' : 'Continue'}
            </button>
          </div>
        </div>
      </footer>}
    </ModalShell>}
    {addingRow && view && <NewCategoryDialog initialName={adding.name} onCancel={() => setAdding(undefined)} stage={{
      parents: view.options.filter(option => option.can_parent),
      submit: (name, parent) => {
        o.change(chooseNew(draft, addingRow, name, parent))
        setAdding(undefined)
        return null
      },
    }} />}
  </>
}
