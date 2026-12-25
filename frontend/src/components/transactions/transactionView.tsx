import type { ReactNode } from 'react'
import { effectiveDecimals, isCashUnit, tradeLeg, uncounted } from '../../lib/transactionRows'
import { txDisplayName } from '../../lib/txName'
import type { Account } from '../../types/account'
import type { Asset } from '../../types/asset'
import type { Category } from '../../types/category'
import type { Transaction } from '../../types/transaction'
import { AmountDisplay } from '../AmountDisplay'
import { TradeLegAmount } from './TradeLegAmount'

type Flag = { text: string; look?: string; why: string }

const RECONCILING = 'Set when this account was reconciled. It changes the balance, not spending.'

// transactionView says how a transaction reads in the list and in its drawer.
export function transactionView({ tx, account, asset, category }: {
  tx: Transaction
  account?: Account
  asset?: Asset
  category?: Category
}) {
  // Per ADR-0013, the unit on a transaction is asset_id. A cash row falls back
  // to the account currency for older rows without an id; a security row only
  // uses its own symbol, never the account currency while that symbol loads.
  const isCash = isCashUnit(tx.asset_id, asset, account)
  const trade = tx.kind === 'trade_leg' ? tradeLeg(tx, asset, account) : null
  const amount: ReactNode = trade ? <TradeLegAmount leg={tx} asset={asset} account={account} /> : (
    <AmountDisplay
      amount={tx.amount}
      currency={asset?.symbol ?? (isCash ? account?.currency ?? 'USD' : undefined) ?? '—'}
      fractionDigits={isCash ? undefined : effectiveDecimals(tx.amount)}
      inflow
    />
  )
  const flow = tx.kind === 'flow'
  // A row its category already keeps out of spending gets no "Hide from
  // spending" (#643); one hidden before it paired can still be unhidden.
  const outside = flow && uncounted(tx, category)
  const hidden = flow && tx.hidden_at != null
  const reconciling = tx.kind === 'opening_balance' || tx.kind === 'adjustment'
  const splits = tx.splits?.length ?? 0
  const flags: Flag[] = []
  if (tx.pending) flags.push({ text: 'Pending', look: 'badge-accent', why: 'Your bank hasn’t posted this yet. Your edits will carry over when it posts.' })
  if (reconciling) flags.push({ text: tx.kind === 'adjustment' ? 'Adjustment' : 'Opening balance', look: 'badge-warn', why: RECONCILING })
  if (hidden) flags.push({ text: 'Hidden', why: 'You hid this transaction. It still counts toward the account balance but not spending, income or budgets.' })
  if (outside) flags.push({ text: 'Not in spending', why: 'This category is not counted in spending, income or budgets.' })
  return {
    // What the bank called it. Buttons are named after it, so they stay the
    // same when the user renames the merchant.
    label: tx.description ?? tx.merchant_name ?? 'transaction',
    // What the user knows it as (#579).
    name: trade?.name ?? (txDisplayName(tx) || '—'),
    amount,
    flow,
    hidden,
    hideable: flow && (hidden || !outside),
    reconciling,
    splits,
    // The bank changed the amount after the split.
    stale: splits > 0 && tx.splits_need_attention === true,
    flags,
    // A bank row the user deleted that sync brought back (#696): say why it's
    // here until the user files it.
    restored: tx.restored_after_user_delete_at != null &&
      (tx.categorization_method === 'guess' || (tx.categorization_method == null && tx.category_id == null))
      ? 'You deleted this, then your bank sent it again. Choose a category to keep it, or hide it to keep it out of spending.'
      : null,
  }
}
