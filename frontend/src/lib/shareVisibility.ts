import { Eye, EyeOff, Lock } from 'lucide-react'
import type { ComponentType } from 'react'
import type { AccountShareVisibility } from '../api/accountShares'

// The one list of sharing levels, their words and their explanations. Both
// the account page control and the household settings table read and draw it.
export const VISIBILITY_OPTIONS: Array<{
  value: AccountShareVisibility
  label: string
  description: string
  icon: ComponentType<{ size?: number }>
}> = [
  {
    value: 'private',
    label: 'Not shared',
    description: 'Hidden from the household. New accounts start here.',
    icon: Lock,
  },
  {
    value: 'reports_only',
    label: 'In household reports',
    description: 'Balance and totals count in household reports. Transactions, merchants and holdings stay private.',
    icon: EyeOff,
  },
  {
    value: 'full_read',
    label: 'Fully visible',
    description: 'Balance and totals count in household reports, and household members can see this account’s transactions, merchants, recurring charges and holdings. Read-only.',
    icon: Eye,
  },
]

export const VISIBILITY_STYLES: Record<AccountShareVisibility, string> = {
  private: '',
  reports_only: 'badge-accent',
  full_read: 'badge-gain',
}

export const VISIBILITY_LABEL: Record<AccountShareVisibility, string> = {
  private: 'Not shared',
  reports_only: 'In household reports',
  full_read: 'Fully visible',
}
