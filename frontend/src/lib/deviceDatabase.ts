// The browser's database under deviceCopy.ts: one table of named rows. It never
// fails. Where the browser keeps nothing, such as in some private windows, it
// stays empty and pages load as they would without it.
const TABLE = 'last'

let opening: Promise<IDBDatabase | null> | null = null

const database = () => (opening ??= new Promise<IDBDatabase | null>((resolve) => {
  try {
    const request = indexedDB.open('offbook', 1)
    request.onupgradeneeded = () => request.result.createObjectStore(TABLE)
    request.onsuccess = () => resolve(request.result)
    request.onerror = () => resolve(null)
  } catch {
    resolve(null)
  }
}))

async function transact(mode: IDBTransactionMode, work: (table: IDBObjectStore) => void): Promise<void> {
  const db = await database()
  if (!db) return
  await new Promise<void>((resolve) => {
    try {
      const transaction = db.transaction(TABLE, mode)
      transaction.oncomplete = transaction.onerror = transaction.onabort = () => resolve()
      work(transaction.objectStore(TABLE))
    } catch {
      resolve()
    }
  })
}

export async function readRows(): Promise<Map<string, unknown>> {
  const rows = new Map<string, unknown>()
  await transact('readonly', (table) => {
    const request = table.openCursor()
    request.onsuccess = () => {
      const cursor = request.result
      if (!cursor) return
      rows.set(String(cursor.key), cursor.value)
      cursor.continue()
    }
  })
  return rows
}

export type Change = {
  // Every row goes first.
  clear?: boolean
  // A row without a value is removed.
  rows?: [name: string, value: unknown][]
}

// changeRows decides what to write from the row under `name` as it is at that
// moment, so no other tab can come in between.
export const changeRows = (name: string, decide: (row: unknown) => Change) => transact('readwrite', (table) => {
  const request = table.get(name)
  request.onsuccess = () => {
    const { clear, rows = [] } = decide(request.result)
    if (clear) table.clear()
    for (const [key, value] of rows) {
      if (value == null) table.delete(key)
      else table.put(value, key)
    }
  }
})
