import { MoreHorizontal } from 'lucide-react'
import { Menu, type MenuItem } from './Menu'

// ariaLabel is the same at every width, so an action is found by name on a
// computer and on a phone.
export type RowAction = MenuItem & { ariaLabel: string }

// RowActionsMenu folds a row's secondary actions behind one icon (#554).
export function RowActionsMenu({ label, actions }: { label: string; actions: RowAction[] }) {
  return (
    <Menu
      label={`Actions for ${label}`}
      triggerLabel={`More actions for ${label}`}
      title="More actions"
      trigger={<MoreHorizontal size={17} />}
      triggerClassName="icon-btn"
      items={actions}
    />
  )
}
