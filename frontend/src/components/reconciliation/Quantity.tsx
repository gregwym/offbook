import { absDecimal } from '../../lib/decimal'
import { exactDigits } from '../../lib/money'
import { AmountDisplay } from '../AmountDisplay'

export type QuantityAsset = { symbol: string; kind: string }

// unitOf names what a quantity counts: money and coins by their code, stocks
// and funds in shares.
function unitOf({ symbol, kind }: QuantityAsset, value: string): string {
  if (kind === 'fiat' || kind === 'crypto') return symbol
  const one = absDecimal(value) === '1'
  return kind === 'equity' || kind === 'fund' ? one ? 'share' : 'shares' : one ? 'unit' : 'units'
}

// Quantity shows an exact amount of an asset with its unit.
export function Quantity({ value, asset, vested, signed, showPlus }: {
  value: string | undefined
  asset: QuantityAsset
  // The amount is only the owned part of a stock plan holding.
  vested?: boolean
  signed?: boolean
  showPlus?: boolean
}) {
  if (value == null) return <AmountDisplay amount={value} />
  const unit = unitOf(asset, value)
  return <AmountDisplay amount={value} currency={vested ? `vested ${unit}` : unit} fractionDigits={exactDigits(value, unit)} signed={signed} showPlus={showPlus} />
}
