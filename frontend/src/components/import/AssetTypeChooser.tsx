import { Fold } from '../ImportDecisions'
import { inputClass } from '../fieldStyles'
import { ASSET_KINDS, assetKindLabel } from '../../types/asset'
import type { ImportAssetType } from '../../types/transaction'

const TYPES = ASSET_KINDS.filter((kind) => kind !== 'fiat')

// AssetTypeChooser asks once per symbol whose asset kind neither the file nor
// one existing asset settles. The rows stay visible as new below; Import waits
// until every symbol has a type, and a changed type re-previews without AI.
export function AssetTypeChooser({ types, fromAI, busy, onChoose }: {
  types: ImportAssetType[]
  // What AI read, by symbol.
  fromAI: Record<string, string>
  busy: boolean
  onChoose: (symbol: string, kind: string) => void
}) {
  if (types.length === 0) return null
  const pending = types.some((asset) => !asset.kind)
  const list = (
    <div className="space-y-2">
      {types.map((asset) => {
        const id = `asset-type-${asset.symbol}`
        const label = asset.name || asset.symbol
        return (
          <div key={asset.symbol} className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1">
            <span className="min-w-0 break-words font-medium text-ink">{label}</span>
            {asset.name && asset.name !== asset.symbol && (
              <span className="text-xs text-sub">{asset.symbol}</span>
            )}
            <label htmlFor={id} className="text-xs text-sub">Asset type{asset.kind && asset.kind === fromAI[asset.symbol] && ' · read by AI'}</label>
            <select
              id={id}
              aria-label={`Asset type for ${asset.symbol}`}
              className={`${inputClass} w-auto min-w-[7.5rem] max-w-full`}
              disabled={busy}
              value={asset.kind ?? ''}
              onChange={(e) => {
                if (e.target.value) onChoose(asset.symbol, e.target.value)
              }}
            >
              <option value="">Choose…</option>
              {TYPES.map((kind) => (
                <option key={kind} value={kind}>{assetKindLabel(kind)}</option>
              ))}
            </select>
          </div>
        )
      })}
    </div>
  )
  // What AI settled takes one line.
  if (types.every((asset) => fromAI[asset.symbol])) {
    return (
      <section aria-label="Asset type for new symbols" className="text-sm">
        <Fold title={`${types.length === 1 ? '1 new symbol has its' : `${types.length} new symbols have their`} asset type · read by AI`}>
          <div className="py-2.5">{list}</div>
        </Fold>
      </section>
    )
  }
  return (
    <section aria-label="Asset type for new symbols" className="space-y-2 rounded-lg border border-line p-3 text-sm">
      <h3 className="font-medium text-ink">Asset type for new symbols</h3>
      <p className="text-xs text-sub">
        {pending
          ? 'Choose a type for each symbol Offbook can’t place yet. This file doesn’t name its type, and the same symbol can be more than one kind of asset. The rows stay below; Import waits for your choice.'
          : 'These rows will be saved under the chosen asset type.'}
      </p>
      {list}
    </section>
  )
}
