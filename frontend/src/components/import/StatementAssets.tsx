import { useState } from 'react'
import { inputClass } from '../fieldStyles'
import type { ImportAssetPreview, ImportResult, ImportReview } from '../../types/transaction'

type Props = {
  result: ImportResult
  review: ImportReview
  busy: boolean
  revise: (review: ImportReview) => void
}

function AssetSymbolField({ asset, busy, onChoose }: {
  asset: ImportAssetPreview
  busy: boolean
  onChoose: (value: string) => void
}) {
  const [value, setValue] = useState(asset.symbol)
  const label = asset.name || asset.source
  return (
    <div className="flex flex-wrap items-center gap-2">
      <label htmlFor={`asset-symbol-${asset.source}`} className="min-w-0 break-words text-xs text-sub">
        {label}
      </label>
      <input
        id={`asset-symbol-${asset.source}`}
        aria-label={`Symbol for ${label}`}
        className={`${inputClass} w-36 uppercase`}
        value={value}
        list="statement-account-assets"
        disabled={busy}
        onChange={(e) => setValue(e.target.value)}
        onBlur={() => onChoose(value)}
        onKeyDown={(e) => {
          if (e.key === 'Enter') {
            e.preventDefault()
            onChoose(value)
          }
        }}
      />
      {asset.needs_confirmation && (
        <span className={asset.asset_status === 'new' ? 'badge badge-accent border-accent/35 bg-tint text-accent' : 'badge border-warn/30 bg-warn-wash text-warn'}>
          {asset.asset_status === 'new' ? 'new asset' : asset.in_account ? 'more than one match' : 'not in your holdings'}
        </span>
      )}
    </div>
  )
}

// StatementAssets shows which asset each security printed on a statement is
// booked to. The owner can change it before the import, unless the statement
// repeats entries that an earlier import booked.
export function StatementAssets({ result, review, busy, revise }: Props) {
  const [changing, setChanging] = useState<string[]>([])
  const assets = result.assets ?? []
  if (assets.length === 0) return null
  const open = (a: ImportAssetPreview) => !a.settled && (a.needs_confirmation || changing.includes(a.source))
  const matched = assets.filter((a) => !open(a))
  const editable = assets.filter(open)
  const choose = (asset: ImportAssetPreview, value: string) => {
    const symbol = value.trim().toUpperCase()
    if (!symbol || symbol === asset.symbol) return
    setChanging((sources) => sources.filter((source) => source !== asset.source))
    revise({ ...review, symbols: { ...review.symbols, [asset.source]: symbol } })
  }
  return (
    <section aria-label="Statement symbols" className="space-y-2 rounded-lg border border-line p-3 text-sm">
      <h3 className="font-medium text-ink">Symbols from this statement</h3>
      {matched.length > 0 && (
        <ul className="space-y-1 text-xs text-sub">
          {matched.map((asset) => (
            <li key={asset.source} className="break-words">
              {asset.name || asset.source} → <span className="font-medium text-body">{asset.symbol}</span>{' '}
              {asset.settled ? 'as in your earlier import' : 'matches your holding'}
              {!asset.settled && (
                <button
                  type="button"
                  className="ml-2 text-accent hover:underline"
                  aria-label={`Change symbol for ${asset.name || asset.source}`}
                  disabled={busy}
                  onClick={() => setChanging((sources) => [...sources, asset.source])}
                >
                  Change
                </button>
              )}
            </li>
          ))}
        </ul>
      )}
      {editable.length > 0 && <>
        {editable.some((a) => a.needs_confirmation) && (
          <p className="text-xs text-sub">
            Offbook could not match these to one holding in this account. Check the ticker or choose one from your account.
          </p>
        )}
        <datalist id="statement-account-assets">
          {(result.account_assets ?? []).map((choice) => (
            <option key={choice.symbol} value={choice.symbol}>{choice.name || choice.symbol}</option>
          ))}
        </datalist>
        <div className="space-y-2">
          {editable.map((asset) => (
            <AssetSymbolField
              key={`${asset.source}-${asset.symbol}`}
              asset={asset}
              busy={busy}
              onChoose={(value) => choose(asset, value)}
            />
          ))}
        </div>
      </>}
    </section>
  )
}
