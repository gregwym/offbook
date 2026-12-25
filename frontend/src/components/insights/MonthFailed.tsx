import { LoadFailed } from '../LoadFailed'
import type { MonthView } from './useMonthView'

export const MonthFailed = ({ view, what }: { view: MonthView; what: string }) =>
  <LoadFailed what={`${what} for ${view.label}`} retry={view.retry} />
