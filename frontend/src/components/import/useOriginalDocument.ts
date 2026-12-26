import { useCallback, useEffect, useState } from 'react'
import type { ImportJob } from '../../types/transaction'
import { hashFileHex } from './importFile'

// The original bytes stay only in this browser tab's memory (never in the
// shared database or sent again). A reopened preview without them asks for the
// local original and checks that it is the same file.
const originals = new Map<string, File>()

// keptOriginal is the file of an earlier reading, if this tab still has it.
export const keptOriginal = (job?: ImportJob): File | null =>
  (job?.content_hash && originals.get(job.content_hash)) || null

export function useOriginalDocument(file: File | null, hash?: string) {
  const [url, setURL] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [known, setKnown] = useState(0)

  useEffect(() => {
    if (!file) return
    let live = true
    void hashFileHex(file).then((h) => {
      if (!h) return
      originals.set(h, file)
      if (live) setKnown((n) => n + 1)
    })
    return () => { live = false }
  }, [file])

  useEffect(() => {
    const original = hash ? originals.get(hash) : undefined
    let next: string | null = null
    if (original && typeof URL.createObjectURL === 'function') {
      try { next = URL.createObjectURL(original) } catch { next = null }
    }
    void Promise.resolve().then(() => setURL(next))
    return () => {
      if (next && typeof URL.revokeObjectURL === 'function') URL.revokeObjectURL(next)
    }
  }, [hash, known])

  const choose = useCallback(async (chosen: File | null) => {
    setError(null)
    if (!chosen || !hash) return
    if (await hashFileHex(chosen) !== hash) {
      setError('That is a different file from the one this preview was read from.')
      return
    }
    originals.set(hash, chosen)
    setKnown((n) => n + 1)
  }, [hash])

  return { url, error, choose }
}
