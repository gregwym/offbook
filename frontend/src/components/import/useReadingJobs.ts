import { useEffect, useRef } from 'react'
import { getImportJob } from '../../api/imports'
import type { ImportJob } from '../../types/transaction'

export const READING_POLL_MS = 2000

// useReadingJobs asks for each statement that is still being read, every two
// seconds, and hands each answer back as soon as it arrives. One that fails is
// left for the next round without holding up the others. It stops when no
// statement is left to read or the caller goes away.
export function useReadingJobs(ids: number[], onJobs: (jobs: ImportJob[]) => void) {
  const idsRef = useRef(ids)
  const answerRef = useRef(onJobs)
  useEffect(() => {
    idsRef.current = ids
    answerRef.current = onJobs
  })
  const active = ids.length > 0
  useEffect(() => {
    if (!active) return
    let live = true
    let timer = 0
    const tick = async () => {
      const asked = idsRef.current
      const results = await Promise.allSettled(asked.map((id) => getImportJob(id)))
      if (!live) return
      const jobs = results.flatMap((result) => (result.status === 'fulfilled' ? [result.value] : []))
      if (jobs.length > 0) answerRef.current(jobs)
      if (live) timer = window.setTimeout(() => void tick(), READING_POLL_MS)
    }
    timer = window.setTimeout(() => void tick(), READING_POLL_MS)
    return () => {
      live = false
      window.clearTimeout(timer)
    }
  }, [active])
}
