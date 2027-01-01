import type { StatementDifference } from '../types/transaction'

// All deferred differences read as one note, so only the first is shown.
export function differencesToShow(differences: StatementDifference[] = []): StatementDifference[] {
  const note = differences.find((d) => d.deferred)
  return differences.filter((d) => !d.deferred || d === note)
}
