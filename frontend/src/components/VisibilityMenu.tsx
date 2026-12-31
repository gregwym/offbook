import { ChevronDown } from 'lucide-react'
import type { AccountShareVisibility } from '../api/accountShares'
import { VISIBILITY_OPTIONS, VISIBILITY_STYLES } from '../lib/shareVisibility'
import { Menu } from './Menu'

// VisibilityMenu is the shared control that shows one account's level and
// lets its owner pick another. It knows nothing about loading or saving:
// callers own those states and the labels that name the account.
export function VisibilityMenu({ value, onChange, triggerLabel, menuLabel = 'Household visibility', disabled = false, busy = false }: {
  value: AccountShareVisibility
  onChange: (next: AccountShareVisibility) => void
  triggerLabel?: string
  menuLabel?: string
  disabled?: boolean
  busy?: boolean
}) {
  const current = VISIBILITY_OPTIONS.find((o) => o.value === value) ?? VISIBILITY_OPTIONS[0]
  const Icon = current.icon
  return (
    <Menu
      label={menuLabel}
      triggerLabel={triggerLabel ?? `Household visibility: ${current.label}`}
      title={current.description}
      triggerClassName={`badge ${VISIBILITY_STYLES[value]} ${busy ? 'opacity-60' : ''}`}
      disabled={disabled || busy}
      trigger={<><Icon size={12} /> {current.label} <ChevronDown size={12} className="opacity-70" /></>}
      items={VISIBILITY_OPTIONS.map(({ value: option, label, description, icon: Option }) => ({
        key: option,
        checked: option === value,
        ariaLabel: label,
        label: (
          <span className="flex max-w-64 items-start gap-2.5 py-1.5">
            <span className="mt-0.5"><Option size={15} /></span>
            <span><span className="block font-medium text-ink">{label}</span><span className="block text-xs text-sub">{description}</span></span>
          </span>
        ),
        onSelect: () => onChange(option),
      }))}
    />
  )
}
