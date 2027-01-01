import { useEffect, useMemo, useState } from 'react'
import { Layers } from 'lucide-react'
import { categoryCatalog } from '../../lib/categoryTree'
import { chooseNew, draftProblem, number, proposals, rowsFor, transactions } from '../../lib/organize'
import { useAuthStore } from '../../store/authStore'
import { useCategoriesStore } from '../../store/categoriesStore'
import type { OrganizeTransaction } from '../../types/organize'
import { ConfirmDialog } from '../ConfirmDialog'
import { ModalShell } from '../ModalShell'
import { NewCategoryDialog } from '../NewCategoryDialog'
import { SourceRecordsModal } from '../transactions/SourceRecordsModal'
import { AnalysisStatus, PreferencesPanel } from './Analysis'
import { Impact } from './Impact'
import { Improvements } from './Improvements'
import { NewCategoryEditor } from './NewCategoryEditor'
import { ReviewTable } from './ReviewTable'
import { active, savedText, useOrganize } from './useOrganize'

// Opening the organizer only reads. The owner decides when the model is
// asked. Then: suggestions (only when there are any), one review list, apply.
// Each question has one place.
const steps = [
  { name: 'Suggestions', title: 'Confirm new categories' },
  { name: 'Review', title: 'Review transactions' },
  { name: 'Apply', title: 'Apply changes' },
]
const link = 'link min-h-10'
const primary = 'btn btn-primary'
const bar = 'inset flex flex-wrap items-center justify-between gap-2'

export function OrganizeTransactions({ waiting = 0, onChange, accountName }: {
  // How many questions and suggestions wait. The button shows it, so that they
  // are seen without opening it.
  waiting?: number
  onChange: () => void
  accountName: (id: number) => string | undefined
}) {
  const user = useAuthStore(s => s.user)
  const isAdmin = user?.is_admin === true
  const o = useOrganize(user?.id ?? 0, onChange)
  const categories = useCategoriesStore(s => s.categories)
  const fetchCategories = useCategoriesStore(s => s.fetch)
  useEffect(() => { void fetchCategories() }, [fetchCategories])
  const [step, setStep] = useState(0)
  // The row a new category is being added for.
  const [adding, setAdding] = useState<{ key: string, name: string }>()
  // The transaction whose original records lie on top.
  const [records, setRecords] = useState<OrganizeTransaction>()
  const [discarding, setDiscarding] = useState(false)
  const { view, run, draft, busy, saved, improved } = o

  const catalog = useMemo(() => categoryCatalog(categories), [categories])
  // Organize's options keep their roles; pickers also show the shared
  // catalog's current icon and color for each category.
  const options = useMemo(() => (view?.options ?? []).map((option) => {
    const look = catalog.get(option.id)
    return look ? { ...option, icon: look.icon ?? null, color: look.color ?? null } : option
  }), [view, catalog])
  const suggested = view && isAdmin ? proposals(view, draft) : []
  const improvements = view?.suggestions ?? []
  const rows = view ? rowsFor(view, draft, isAdmin) : []
  const selected = rows.filter(r => r.selected.length)
  const count = selected.reduce((n, r) => n + r.selected.length, 0)
  const problem = view ? draftProblem(suggested, view.options) : ''
  const first = suggested.length || improvements.length ? 0 : 1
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
    <button type="button" disabled={!!busy} aria-label={`Organize transactions${waiting > 0 ? ` · ${number(waiting)}` : ''}`} className="btn" onClick={open}>
      <Layers size={16} /> Organize{waiting > 0 && <span className="badge badge-accent -my-1">{number(waiting)}</span>}
    </button>
    {o.open && <ModalShell look="full" title="Organize transactions" onClose={o.close}
      headerExtra={reviewing && <ol className="mt-3 flex gap-2 text-xs font-medium">
        {steps.map(({ name }, i) => i >= first && <li key={name} aria-current={current === i ? 'step' : undefined}
          className={'grow border-t-[3px] pt-1.5 ' + (current >= i ? 'border-accent text-accent' : 'border-line text-sub')}>
          {current > i ? '✓' : i - first + 1} {name}
        </li>)}
      </ol>}>
      <div key={reviewing ? current : 'status'} className="sheet-body space-y-4">
        {busy && <p role="status" className="note">{busy}</p>}
        {o.failure && <div role="alert" className="note note-warn space-y-2">
          <p>{o.failure.text}</p>
          <button type="button" disabled={!!busy} className={link} onClick={o.failure.retry}>Try again</button>
        </div>}
        {o.message && <p role="status" className="note">{o.message}</p>}
        {saved && <>
          <p role="status" className="note">{savedText(saved, view?.unsettled)}</p>
          {saved.refused.length > 0 && <div role="alert" className="note note-warn space-y-2">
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
        {improved && !saved && <div role="status" className="note flex flex-wrap items-center justify-between gap-x-4 gap-y-1">
          <span className="min-w-0 break-words">{improved.text}</span>
          {improved.receiptId && <button type="button" disabled={!!busy} className={link} onClick={() => void o.undo(improved.receiptId!)}>Undo</button>}
        </div>}
        {!saved && run && opening && <AnalysisStatus run={run} busy={!!busy} onPause={() => void o.pause()}
          onContinue={() => void o.analyze()} onDiscard={() => o.decided ? setDiscarding(true) : void o.discard()} />}
        {(o.estimate || o.editing) && view && <PreferencesPanel model={model} estimate={o.estimate} preferences={view.preferences} rules={view.rules}
          busy={!!busy} onSave={text => void o.savePreferences(text)} onCancel={o.closePanel} />}
        {working && opening && view.model && <section aria-label="Analysis" className={bar}>
          <span className="text-sub">{view.pending
            ? `${number(view.pending)} ${view.pending === 1 ? 'merchant' : 'merchants'} not analyzed yet. Nothing is sent to ${model} until you choose.`
            : 'Changed models or categories?'}</span>
          <div className="flex flex-wrap items-center gap-3">
            {view.pending > 0 && <button type="button" disabled={!!busy} className={primary}
              onClick={() => void o.analyze()}>Analyze new merchants</button>}
            <button type="button" disabled={!!busy} className={link} onClick={o.edit}>Preferences</button>
            <button type="button" disabled={!!busy} className={link} onClick={() => void o.offer()}>Re-analyze all merchants</button>
          </div>
        </section>}
        {working && opening && improvements.length > 0 && <Improvements list={improvements} options={view.options} busy={!!busy} accountName={accountName} onRecords={setRecords}
          onApply={o.accept} onDismiss={o.dismiss} />}
        {working && !rows.length && !improvements.length && <p role="status">Nothing to organize.</p>}
        {reviewing && <>
          {(current > 0 || suggested.length > 0) && <h3 className="text-xl font-semibold text-ink">{steps[current].title}</h3>}
          {current === 0 && suggested.map(p => <NewCategoryEditor key={p.key} proposal={p} options={options}
            onChange={next => o.change({ ...draft, created: { ...draft.created, [p.key]: next } })} />)}
          {current === 1 && <ReviewTable rows={rows} options={options} proposals={suggested} draft={draft} busy={!!busy} accountName={accountName} onRecords={setRecords}
            onChange={o.change} onNew={isAdmin ? (key, name) => setAdding({ key, name }) : undefined} />}
          {current === 2 && <Impact rows={selected} options={view.options} unsettled={view.unsettled} />}
        </>}
      </div>
      {reviewing && <footer className="sheet-foot block">
        {current === 0 && problem && <p role="alert" className="mb-2 text-loss">{problem}</p>}
        <div className="flex flex-wrap items-center justify-between gap-2">
          {current > first && <button type="button" disabled={!!busy} className="link min-h-11 px-2" onClick={() => setStep(current - 1)}>Back</button>}
          <div className="ml-auto flex flex-wrap items-center justify-end gap-3">
            {current === 1 && <span className="text-xs text-sub">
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
    {discarding && <ConfirmDialog title="Discard this analysis?" action="Discard" onConfirm={o.discard} onClose={() => setDiscarding(false)}>
      The choices you made go away with it. Your transactions stay as they are.
    </ConfirmDialog>}
    {records && <SourceRecordsModal title="Original records" sub={records.name} accountID={records.account_id} transactionID={records.id}
      onClose={() => setRecords(undefined)} />}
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
