import { DateDisplay } from './DateDisplay'

// PriceDate says how old a valuation's price is. An old price still counts in
// every total, so the date is information, not a warning; today's needs none.
export function PriceDate({ value, label }: { value?: string; label: string }) {
  if (!value || value.slice(0, 10) >= new Date().toISOString().slice(0, 10)) return null
  return (
    <div className="text-xs font-normal text-gray-500">
      {label} <DateDisplay value={value} />
    </div>
  )
}
