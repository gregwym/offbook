import type { ComponentProps } from 'react'
import { useLocation } from 'react-router-dom'
import { ModalShell } from '../ModalShell'

// DetailSheet is what a card's ↗ opens. It is part of the page's address, so
// the way back from a page behind it finds it open and scrolled as it was.
export function DetailSheet(props: Omit<ComponentProps<typeof ModalShell>, 'dismissable' | 'place'>) {
  return <ModalShell dismissable place={useLocation().key} {...props} />
}
