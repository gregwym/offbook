import type { ReactNode } from 'react'
import { Link } from 'react-router-dom'
import { assetTransactionsHref } from '../lib/accountActions'
import { num, priceDigits } from '../lib/money'
import { RECONNECT_PATH } from '../lib/plaidReconnect'
import { syncQuiet } from '../lib/syncReminder'
import { splitVesting, type Award } from '../lib/vesting'
import type { Account, AccountPosition } from '../types/account'
import { ASSET_KINDS, assetKindLabel } from '../types/asset'
import { AmountDisplay } from './AmountDisplay'
import { DateDisplay } from './DateDisplay'
import { Gain } from './Gain'
import { ReportedHoldings } from './HoldingSources'
import { PriceDate } from './PriceDate'
import { RowLink } from './RowLink'

// One grid for the head and every row. A narrow list puts the quantity under
// the name and leaves the unit price to the asset's own page.
const COLUMNS = 'grid grid-cols-[minmax(0,1fr)_auto_auto] @2xl:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)_minmax(0,1fr)_minmax(0,1fr)_auto]'
const ROW = 'col-span-full grid grid-cols-subgrid items-center gap-x-3 px-3.5 md:px-5'

export function AccountHoldings({ account, refreshAccount }: { account: Account; refreshAccount: () => void }) {
  const positions = account.positions ?? []
  const owned = positions.filter((position) => !position.vesting_state || num(position.vested_quantity ?? '0') !== 0)
  const awards = positions.flatMap((position) => splitVesting(position).awards.map((award) => ({ position, award })))

  return (
    <div className="space-y-4">
      {account.holdings_notice && <p className="note note-warn wrap-anywhere whitespace-pre-line">{account.holdings_notice}</p>}
      <section className="card overflow-clip" aria-labelledby="holdings-title">
        <div className="px-3.5 py-3 md:px-5">
          <h2 id="holdings-title" className="card-title">Holdings</h2>
          {account.holdings_gain && (
            <p className="text-xs text-sub">
              <Gain {...account.holdings_gain} currency={account.currency} className="font-medium" /> since bought
              {account.holdings_gain.unknown > 0 && ` · ${account.holdings_gain.unknown} without a known cost left out`}
            </p>
          )}
        </div>
        {account.holdings_pending && !account.holdings_notice ? (
          <p className={`empty border-t border-line ${syncQuiet(account) ? '' : 'text-warn'}`}>
            Holdings unavailable. <Link to={RECONNECT_PATH} className="underline">Check connection</Link>
          </p>
        ) : positions.length === 0 ? (
          <p className="empty border-t border-line">{account.balance_complete ? 'No holdings yet. Record a trade or import a statement.' : 'No confirmed holdings yet.'}</p>
        ) : (
          <div className="@container">
            <div role="table" aria-labelledby="holdings-title" className={COLUMNS}>
              <div role="row" className={`table-head min-h-9 ${ROW}`}>
                <span role="columnheader">Asset</span>
                <span role="columnheader" className="hidden text-right @2xl:block">Quantity</span>
                <span role="columnheader" className="hidden text-right @2xl:block">Price</span>
                <span role="columnheader" className="text-right">Value</span>
                <span role="columnheader" className="w-7"><span className="sr-only">Transactions</span></span>
              </div>
              {ASSET_KINDS.map((kind) => {
                const group = owned.filter((position) => (position.allocation_kind ?? position.kind) === kind)
                if (group.length === 0) return null
                return (
                  <div key={kind} role="rowgroup" aria-label={assetKindLabel(kind)} className="col-span-full grid grid-cols-subgrid border-line nth-[n+3]:border-t">
                    <div role="row" className={`min-h-9 bg-canvas ${ROW}`}>
                      <span role="rowheader" className="col-span-full text-xs font-semibold text-sub">{assetKindLabel(kind)}</span>
                    </div>
                    {group.map((position) => <Holding key={position.asset_id} account={account} position={position} />)}
                  </div>
                )
              })}
              {awards.length > 0 && (
                <div role="rowgroup" aria-label="RSUs" className="col-span-full grid grid-cols-subgrid border-line nth-[n+3]:border-t">
                  <div role="row" className={`min-h-9 bg-canvas ${ROW}`}>
                    <span role="rowheader" className="col-span-full text-xs text-sub"><b className="font-semibold">RSUs</b> · Not in your balance</span>
                  </div>
                  {awards.map(({ position, award }) => <AwardRow key={position.asset_id + award.status} account={account} position={position} award={award} />)}
                </div>
              )}
            </div>
          </div>
        )}
      </section>
      <ReportedHoldings account={account} refreshAccount={refreshAccount} />
    </div>
  )
}

// Holding is the part of a position that is owned and counted in the balance.
function Holding({ account, position }: { account: Account; position: AccountPosition }) {
  const { owned, awards } = splitVesting(position)
  return (
    <Row account={account} position={position} quantity={owned}
      note={<>
        {position.balance_unconfirmed && <div className="text-xs text-warn">Unverified · no opening or reported quantity</div>}
        {awards.length === 0 && position.vesting_reason && <div className="text-xs text-warn wrap-anywhere">{position.vesting_reason}</div>}
      </>}>
      <div className="font-semibold text-ink">
        {position.value === null
          ? <span className="text-xs font-medium text-warn">{position.balance_unconfirmed ? 'Quantity unverified' : 'No price yet'}</span>
          : <AmountDisplay amount={position.value} currency={account.currency} />}
        {position.gain && position.cost && <div className="text-xs font-medium"><Gain gain={position.gain} cost={position.cost} currency={account.currency} /></div>}
      </div>
    </Row>
  )
}

// AwardRow is a part of a position that no balance counts, so its value is
// quieter than the ones that add up.
function AwardRow({ account, position, award }: { account: Account; position: AccountPosition; award: Award }) {
  const unknown = award.status === 'Vesting unknown'
  return (
    <Row account={account} position={position} quantity={award.quantity} award={award.status}
      note={position.vesting_reason && <div className="text-xs text-warn wrap-anywhere">{position.vesting_reason}</div>}>
      <div className="text-sub">
        {award.value !== null && <AmountDisplay amount={award.value} currency={account.currency} />}
        <div className={`text-xs ${unknown ? 'text-warn' : ''}`}>{award.status}</div>
      </div>
    </Row>
  )
}

function Row({ account, position, quantity, award, note, children }: {
  account: Account
  position: AccountPosition
  quantity: string
  award?: Award['status']
  note?: ReactNode
  children: ReactNode
}) {
  const { symbol, display_name: name } = position
  return (
    <div role="row" className={`relative border-t border-line py-3 hover:bg-canvas ${ROW}`}>
      <div role="cell" className="flex min-w-0 items-center gap-3">
        <span aria-hidden="true" className="grid size-9 shrink-0 place-items-center rounded-md bg-tint text-xs font-semibold text-accent">{symbol.slice(0, 1)}</span>
        <div className="min-w-0">
          <div className="font-semibold text-ink wrap-anywhere">{symbol}</div>
          {name && name !== symbol && <div className="truncate text-xs text-sub">{name}</div>}
          {(position.kind !== 'fiat' || symbol !== account.currency) && <div className="text-xs text-sub wrap-anywhere @2xl:hidden">{quantity} units</div>}
          {note}
        </div>
      </div>
      <div role="cell" className="hidden text-right text-body wrap-anywhere @2xl:block">{quantity}</div>
      <div role="cell" className="hidden text-right text-body @2xl:block">
        {position.price ? <AmountDisplay amount={position.price} currency={account.currency} fractionDigits={priceDigits(position.price)} /> : <span className="text-soft">—</span>}
        {position.price_as_of && <div className="text-xs text-sub"><DateDisplay value={position.price_as_of} /></div>}
      </div>
      <div role="cell" className="text-right">
        {children}
        <div className="@2xl:hidden"><PriceDate value={position.price_as_of} label="Price from" /></div>
      </div>
      <div role="cell" className="flex justify-end">
        <RowLink wide to={assetTransactionsHref(account.id, position.asset_id)} label={`${symbol} ${name ?? ''} (${award ?? assetKindLabel(position.kind)}) transactions`} />
      </div>
    </div>
  )
}
