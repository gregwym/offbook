// Written before the number. Anything else, such as BTC or a fund's ticker, follows it.
export const CURRENCY_SYMBOL: Record<string, string> = { USD: '$', EUR: '€', GBP: '£', JPY: '¥', CAD: 'CA$', AUD: 'A$', CNY: 'CN¥', HKD: 'HK$' }

const FRACTION: Record<string, number> = { JPY: 0, BTC: 8, ETH: 6 }

// moneyParts cuts a decimal string for reading. Money is NUMERIC(30,18), and a
// Number loses digits at crypto scale, so Intl only groups the whole part.
export function moneyParts(amount: string, currency = 'USD', fractionDigits?: number) {
  const value = amount.trim()
  const [int = '0', frac = ''] = value.replace(/^[-+]/, '').split('.')
  const digits = fractionDigits ?? FRACTION[currency] ?? 2
  return {
    negative: value.startsWith('-'),
    zero: !/[1-9]/.test(value),
    whole: (CURRENCY_SYMBOL[currency] ?? '') + new Intl.NumberFormat('en-US').format(BigInt(int || '0')),
    // The decimals, with the unit where it follows the number.
    rest: (digits > 0 ? '.' + frac.padEnd(digits, '0').slice(0, digits) : '') + (CURRENCY_SYMBOL[currency] ? '' : ` ${currency}`),
  }
}

// moneyText is an amount where only text can go, such as an accessible name.
export function moneyText(amount: string, currency?: string): string {
  const { negative, whole, rest } = moneyParts(amount, currency)
  return (negative ? '−' : '') + whole + rest
}

// priceDigits keeps a price under a dollar readable.
export const priceDigits = (price: string): number => num(price) >= 1 ? 2 : num(price) >= 0.01 ? 4 : 8

// exactDigits keeps every decimal an amount carries, for checks where a small
// difference matters. Money keeps its cents.
export const exactDigits = (amount: string, currency: string): number =>
  Math.max(CURRENCY_SYMBOL[currency] ? FRACTION[currency] ?? 2 : 0, (amount.split('.')[1] ?? '').replace(/0+$/, '').length)

// num is for drawing only: bar heights, line points and shares. Text shows the exact string.
export const num = (s: string): number => Number.parseFloat(s) || 0

// moneyScale picks round axis values around min and max, and writes them short:
// $240k, $255k. Only an axis may round money.
export function moneyScale(min: number, max: number, currency = 'USD', steps = 3): { ticks: number[]; label: (value: number) => string } {
  const spread = max - min || Math.abs(max) * 0.1 || 1
  const raw = spread / steps
  const magnitude = 10 ** Math.floor(Math.log10(raw))
  const step = [1, 2, 2.5, 5, 10].map((m) => m * magnitude).find((s) => s >= raw * 0.999) ?? raw
  const first = Math.floor(min / step + 1e-9)
  const last = Math.max(Math.ceil(max / step - 1e-9), first + 1)
  const ticks = Array.from({ length: last - first + 1 }, (_, i) => (first + i) * step)
  const top = Math.max(...ticks.map(Math.abs))
  const [unit, suffix] = top >= 1e9 ? [1e9, 'B'] : top >= 1e6 ? [1e6, 'M'] : top >= 1e3 ? [1e3, 'k'] : [1, '']
  const digits = [0, 1, 2].find((d) => Number.isInteger(Math.round((step / unit) * 10 ** d * 1e6) / 1e6)) ?? 2
  const label = (value: number) => {
    const symbol = CURRENCY_SYMBOL[currency]
    const short = Math.abs(value / unit).toLocaleString('en-US', { minimumFractionDigits: value ? digits : 0, maximumFractionDigits: digits })
    return `${value < 0 ? '−' : ''}${symbol ?? ''}${short}${value ? suffix : ''}${symbol ? '' : ` ${currency}`}`
  }
  return { ticks, label }
}

// share is part of total as "41%". Something under one percent still shows.
export function share(part: number, total: number): string {
  if (!(total > 0) || part <= 0) return '0%'
  const pct = (part / total) * 100
  return pct < 1 ? '<1%' : `${Math.round(pct)}%`
}

// goalPercent rounds how much of a goal is saved, but 100 means all of it.
export function goalPercent(progress: number): number {
  const pct = Math.round(progress * 100)
  return progress < 1 ? Math.min(pct, 99) : pct
}
