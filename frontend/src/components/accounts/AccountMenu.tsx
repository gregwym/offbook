import { useState } from 'react'
import { ChartLine, Ellipsis, EyeOff, FileStack, Pencil, Scale, Upload, Wallet, type LucideIcon } from 'lucide-react'
import { useNavigate } from 'react-router-dom'
import { useOriginState } from '../../lib/origin'
import { accountReconciliationHref, canUpdateBalance, isBrokerage, isFixedAsset } from '../../lib/accountActions'
import { useAccountsStore } from '../../store/accountsStore'
import type { Account } from '../../types/account'
import type { ImportJob } from '../../types/transaction'
import { ConfirmDialog } from '../ConfirmDialog'
import { ImportTransactionsModal } from '../ImportTransactionsModal'
import { Menu } from '../Menu'
import { TradeFormModal } from '../TradeFormModal'
import { SourceRecordsModal } from '../transactions/SourceRecordsModal'
import { UpdateBalanceModal } from '../UpdateBalanceModal'
import { AccountFormModal } from './AccountFormModal'

export type AccountAction = 'trade' | 'balance' | 'import' | 'sources' | 'edit'

// AccountMenu offers what can be done with one account, on its row and on its
// page. The page shows some of these as buttons and leaves them out here.
export function AccountMenu({ account, shown = [], look = 'icon-btn', onSelect, onHide }: {
  account: Account
  shown?: AccountAction[]
  look?: string
  onSelect: (action: AccountAction) => void
  onHide: () => void
}) {
  const navigate = useNavigate()
  const state = useOriginState()
  const fixedAsset = isFixedAsset(account)
  const item = (key: AccountAction, icon: LucideIcon, text: string) => ({ key, label: <Line icon={icon} text={text} />, onSelect: () => onSelect(key) })
  return (
    <Menu
      label={`${account.name} actions`}
      triggerLabel={`Manage ${account.name}`}
      trigger={<Ellipsis size={18} />}
      triggerClassName={look}
      items={[
        ...(isBrokerage(account) ? [item('trade', ChartLine, 'Record trade')] : []),
        ...(canUpdateBalance(account) ? [item('balance', Wallet, fixedAsset ? 'Update value' : 'Update balance')] : []),
        ...(fixedAsset ? [] : [item('import', Upload, 'Import transactions')]),
        ...(fixedAsset ? [] : [{ key: 'reconcile', label: <Line icon={Scale} text="Reconciliation" />, onSelect: () => navigate(accountReconciliationHref(account.id), { state }) }]),
        ...(account.plaid_item_id && !fixedAsset ? [item('sources', FileStack, 'Sources')] : []),
        item('edit', Pencil, 'Edit account'),
        { key: 'hide', label: <Line icon={EyeOff} text="Hide account" />, onSelect: onHide },
      ].filter((i) => !shown.some((s) => s === i.key))}
    />
  )
}

function Line({ icon: Icon, text }: { icon: LucideIcon; text: string }) {
  return <><Icon size={16} className="shrink-0 text-sub" aria-hidden="true" /> {text}</>
}

// AccountDialog is the form behind one of those actions.
export function AccountDialog({ account, action, importJob, importList, onClose, onChange, onDeleted }: {
  account: Account
  action: AccountAction
  // The reading that Import opens on.
  importJob?: ImportJob
  importList?: boolean
  onClose: () => void
  // The account, its balance or its transactions changed.
  onChange: () => void
  onDeleted?: () => void
}) {
  const { accounts, update, remove } = useAccountsStore()
  const [deleting, setDeleting] = useState(false)
  const fixedAsset = isFixedAsset(account)
  switch (action) {
    case 'trade':
      return fixedAsset ? null : <TradeFormModal account={account} onClose={onClose} onRecorded={onChange} />
    case 'balance':
      return <UpdateBalanceModal account={account} onClose={onClose} onUpdated={onChange} />
    case 'import':
      return fixedAsset ? null : <ImportTransactionsModal accounts={accounts.some((a) => a.id === account.id) ? accounts : [account]} initialAccountID={account.id} initialJob={importJob} showList={importList} onClose={onClose} onImported={onChange} onUndone={onChange} onDismissed={onChange} />
    case 'sources':
      return fixedAsset ? null : <SourceRecordsModal title="Sources" sub={account.name} accountID={account.id} onClose={onClose} />
    case 'edit':
      return (
        <>
          <AccountFormModal
            mode="edit"
            account={account}
            onClose={onClose}
            onSubmit={async (input) => {
              await update(account.id, input)
              onClose()
              onChange()
            }}
            onDelete={() => setDeleting(true)}
          />
          {deleting && (
            <ConfirmDialog
              title="Delete this account?"
              sub={account.name}
              onConfirm={async () => {
                await remove(account.id)
                onClose()
                onDeleted?.()
              }}
              onClose={() => setDeleting(false)}
            >
              {fixedAsset
                ? 'It leaves your accounts and net worth. Loans that point at it go back to “not added here”, and its past value updates stay.'
                : 'It leaves your accounts and net worth. Its past transactions stay.'}
            </ConfirmDialog>
          )}
        </>
      )
  }
}
