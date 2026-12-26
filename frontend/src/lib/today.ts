// localDay is the date of a moment where the user is, as YYYY-MM-DD.
export function localDay(at: string | Date): string {
  const date = new Date(at)
  return [date.getFullYear(), date.getMonth() + 1, date.getDate()].map((n) => String(n).padStart(2, '0')).join('-')
}

export const todayISO = (): string => localDay(new Date())
