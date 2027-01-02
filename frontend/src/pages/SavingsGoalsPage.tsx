// SavingsGoalsPage — served at both `/savings-goals` (personal) and `/h/goals`
// (household); useScopedGoals reads the active book and says whether this
// member may change it. Only personal goals link an account.
import { useEffect, useState } from 'react'
import { PiggyBank, Plus } from 'lucide-react'
import { ContributionModal } from '../components/goals/ContributionModal'
import { GoalCard } from '../components/goals/GoalCard'
import { GoalDrawer } from '../components/goals/GoalDrawer'
import { GoalFormModal } from '../components/goals/GoalFormModal'
import { LoadFailed } from '../components/LoadFailed'
import { NoHousehold } from '../components/NoHousehold'
import { PageHeader } from '../components/PageHeader'
import { ScopeSwitch } from '../components/ScopeSwitch'
import { StaleNote } from '../components/StaleNote'
import { useScopedGoals } from '../hooks/useScopedGoals'
import { useAccountsStore } from '../store/accountsStore'
import type { SavingsGoal } from '../types/savingsGoal'

export function SavingsGoalsPage() {
  const {
    scope,
    rows,
    loaded,
    failed,
    answers,
    canMutate,
    householdMissing,
    create,
    update,
    remove,
    contribute,
    history,
    reload,
  } = useScopedGoals()
  const { accounts, hidden, fetch: fetchAccounts, fetchHidden } = useAccountsStore()
  const isHidden = (id?: number | null) => !!hidden?.some((a) => a.id === id)
  const [adding, setAdding] = useState(false)
  const [openID, setOpenID] = useState<number | null>(null)
  const [editing, setEditing] = useState<SavingsGoal | null>(null)
  const [contributing, setContributing] = useState<SavingsGoal | null>(null)

  const isHousehold = scope === 'household'
  const [seenScope, setSeenScope] = useState(scope)
  // Any drawer or form open in the old book closes when the book changes.
  if (seenScope !== scope) {
    setSeenScope(scope)
    setAdding(false)
    setOpenID(null)
    setEditing(null)
    setContributing(null)
  }

  useEffect(() => {
    if (isHousehold) return
    void fetchAccounts()
    void fetchHidden()
  }, [isHousehold, fetchAccounts, fetchHidden])

  const opened = rows.find((g) => g.id === openID)

  return (
    <div>
      <PageHeader title={isHousehold ? 'Shared goals' : 'Goals'} scope={<ScopeSwitch />}>
        {canMutate && (
          <button type="button" onClick={() => setAdding(true)} className="btn btn-primary">
            <Plus size={16} /> {isHousehold ? 'New shared goal' : 'New goal'}
          </button>
        )}
      </PageHeader>

      {householdMissing ? <NoHousehold /> : (
      <>
      <StaleNote answers={answers} retry={reload} />

      {failed ? (
        <LoadFailed what="your goals" retry={reload} />
      ) : rows.length === 0 ? (
        <div className="card empty">
          {!loaded ? 'Loading…' : (
            <>
              <PiggyBank size={24} className="mx-auto mb-2 text-soft" aria-hidden="true" />
              <p>
                {!isHousehold
                  ? 'No goals yet. Name something you’re saving for and add to it as you go.'
                  : canMutate
                    ? 'No shared goals yet. Create one to start tracking household savings.'
                    : 'No shared goals yet. Ask an owner or contributor to create one.'}
              </p>
              {canMutate && (
                <button type="button" onClick={() => setAdding(true)} className="btn btn-primary mt-4">
                  <Plus size={16} /> {isHousehold ? 'Create the first shared goal' : 'Create your first goal'}
                </button>
              )}
            </>
          )}
        </div>
      ) : (
        <div className="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
          {rows.map((g) => (
            <GoalCard key={g.id} goal={g} onOpen={() => setOpenID(g.id)} onContribute={canMutate ? () => setContributing(g) : undefined} />
          ))}
        </div>
      )}
      </>
      )}

      {opened && (
        <GoalDrawer
          goal={opened}
          account={accounts.find((a) => a.id === opened.account_id)?.name ?? (isHidden(opened.account_id) ? 'Hidden account' : undefined)}
          loadHistory={history}
          onContribute={canMutate ? () => setContributing(opened) : undefined}
          onEdit={canMutate ? () => { setOpenID(null); setEditing(opened) } : undefined}
          onDelete={canMutate ? () => remove(opened.id) : undefined}
          onClose={() => setOpenID(null)}
        />
      )}
      {(adding || editing) && (
        <GoalFormModal
          isHousehold={isHousehold}
          goal={editing ?? undefined}
          accounts={accounts}
          linkedToHidden={isHidden(editing?.account_id)}
          onClose={() => { setAdding(false); setEditing(null) }}
          onSubmit={async (input) => {
            await (editing ? update(editing.id, input) : create(input))
            setAdding(false)
            setEditing(null)
          }}
        />
      )}
      {contributing && (
        <ContributionModal
          goal={contributing}
          onClose={() => setContributing(null)}
          onSubmit={async (amount) => {
            await contribute(contributing.id, amount)
            setContributing(null)
          }}
        />
      )}
    </div>
  )
}
