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
      <span className={asset.asset_status === 'new' ? 'badge badge-accent border-accent/35 bg-tint text-accent' : 'badge border-warn/30 bg-warn-wash text-warn'}>
        {asset.asset_status === 'new' ? 'new asset' : 'not in your holdings'}
      </span>
    </div>
  )
}

// StatementAssets shows how each security printed on a statement maps to the
// account. Matched holdings are named; unmatched symbols can be confirmed or
// corrected before any ledger row or asset is created.
export function StatementAssets({ result, review, busy, revise }: Props) {
  const assets = result.assets ?? []
  if (assets.length === 0) return null
  const matched = assets.filter((a) => !a.needs_confirmation)
  const unmatched = assets.filter((a) => a.needs_confirmation)
  const choose = (asset: ImportAssetPreview, value: string) => {
    const symbol = value.trim().toUpperCase()
    if (!symbol || symbol === asset.symbol) return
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
              {asset.in_account ? 'matches your holding' : 'uses the existing asset'}
            </li>
          ))}
        </ul>
      )}
      {unmatched.length > 0 && <>
        <p className="text-xs text-sub">
          These did not match a holding in this account. Confirm the ticker or choose one from your account before importing.
        </p>
        <datalist id="statement-account-assets">
          {(result.account_assets ?? []).map((choice) => (
            <option key={choice.symbol} value={choice.symbol}>{choice.name || choice.symbol}</option>
          ))}
        </datalist>
        <div className="space-y-2">
          {unmatched.map((asset) => (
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
