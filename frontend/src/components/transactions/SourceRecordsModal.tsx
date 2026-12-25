import type { ReactNode } from 'react'
import { ModalShell } from '../ModalShell'
import { SourceRecordList } from '../SourceRecordList'

// SourceRecordsModal shows what the banks and files said, about a whole
// account or behind one transaction.
export function SourceRecordsModal({ title, sub, accountID, transactionID, onClose }: {
  title: string
  sub?: ReactNode
  accountID: number
  transactionID?: number
  onClose: () => void
}) {
  return (
    <ModalShell title={title} sub={sub} size="lg" dismissable onClose={onClose}>
      <div className="sheet-body"><SourceRecordList accountID={accountID} transactionID={transactionID} /></div>
    </ModalShell>
  )
}
