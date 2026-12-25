import { LoadFailed } from '../LoadFailed'
import type { PeriodView } from './view'

export const PeriodFailed = ({ view, what }: { view: PeriodView; what: string }) =>
  <LoadFailed what={`${what} for ${view.period.label}`} retry={view.retry} />
