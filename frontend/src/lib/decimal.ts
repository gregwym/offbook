// Exact decimal-string arithmetic for money deltas. Money arrives as decimal
// strings (NUMERIC(30,18)); Number math loses precision at crypto scale.

const SCALE = 18

function toScaled(s: string): bigint {
  const t = (s ?? '').trim()
  if (!/^[+-]?\d*\.?\d*$/.test(t) || t === '' || t === '.' ) return 0n
  const neg = t.startsWith('-')
  const abs = t.replace(/^[+-]/, '')
  const [i = '0', f = ''] = abs.split('.')
  const scaled = BigInt(i || '0') * 10n ** BigInt(SCALE) + BigInt((f + '0'.repeat(SCALE)).slice(0, SCALE))
  return neg ? -scaled : scaled
}

function fromScaled(d: bigint): string {
  const neg = d < 0n
  const abs = neg ? -d : d
  const digits = abs.toString().padStart(SCALE + 1, '0')
  const int = digits.slice(0, -SCALE)
  const frac = digits.slice(-SCALE).replace(/0+$/, '')
  return `${neg ? '-' : ''}${int}${frac ? '.' + frac : ''}`
}

// subDecimal returns a - b as a plain decimal string with trailing zeros trimmed.
export function subDecimal(a: string, b: string): string {
  return fromScaled(toScaled(a) - toScaled(b))
}

// mulDecimal returns a × b as a plain decimal string.
export function mulDecimal(a: string, b: string): string {
  return fromScaled(toScaled(a) * toScaled(b) / 10n ** BigInt(SCALE))
}

// addDecimal returns a + b as a plain decimal string.
export function addDecimal(a: string, b: string): string {
  return subDecimal(a, subDecimal('0', b))
}

// wholeDecimal rounds to the nearest whole number.
export function wholeDecimal(a: string): string {
  const v = toScaled(a)
  const one = 10n ** BigInt(SCALE)
  return ((v + (v < 0n ? -one : one) / 2n) / one).toString()
}

// absDecimal returns |a| as a plain decimal string.
export function absDecimal(a: string): string {
  const t = (a ?? '').trim()
  return t.startsWith('-') ? subDecimal('0', t) : subDecimal(t, '0')
}

// isZero tells an exact zero, however many zeros it is written with.
export const isZero = (a: string): boolean => toScaled(a) === 0n
