import { ModalShell } from '../ModalShell'
import { SourceRecordList } from '../SourceRecordList'

export function SourceRecordsModal({ accountID, onClose }: { accountID: number; onClose: () => void }) {
  return (
    <ModalShell title="Sources" size="lg" dismissable onClose={onClose}>
      <div className="sheet-body"><SourceRecordList accountID={accountID} /></div>
    </ModalShell>
  )
}
