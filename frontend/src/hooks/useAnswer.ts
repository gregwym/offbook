import { useCallback, useEffect, useState, useSyncExternalStore } from 'react'
import { type Answer, answerTo, onReturn, open, shownSince, watch, watchAll } from '../lib/readCache'

// useAnswer shows the last answer to a request at once and reads it again each
// time a page opens with it, after a change, and when the user comes back to
// the tab (readCache.ts). `key` names the book, the request and everything it
// depends on. Without a key it reads nothing.
export function useAnswer<T>(key: string | null, read: () => Promise<T>): Answer<T> & { reload: () => Promise<void> } {
  const answer = useSyncExternalStore(
    useCallback((watcher) => watch(key ?? '', watcher), [key]),
    () => answerTo<T>(key ?? ''),
  )
  const reload = useCallback(
    async () => { if (key != null) await open(key, read) },
    // The key names all that `read` depends on; it is a new function on every render.
    // eslint-disable-next-line react-hooks/exhaustive-deps
    [key],
  )
  useEffect(() => { void reload() }, [reload])
  return { ...answer, reload }
}

// useLastAnswer follows a request that a store reads.
export const useLastAnswer = (key: string | null): Answer<unknown> | null => useSyncExternalStore(
  useCallback((watcher) => (key ? watch(key, watcher) : () => {}), [key]),
  () => (key ? answerTo(key) : null),
)

// useShownSince says from when the oldest figure on screen is, while figures of
// an earlier visit wait for newer ones.
export const useShownSince = () => useSyncExternalStore(watchAll, shownSince)

// useHeld keeps the last value of this group while the next one loads, such as
// one month's figures until those of another month are here.
export function useHeld<T>(value: T | undefined, group: string): T | undefined {
  const [held, setHeld] = useState({ group, value })
  if (value !== undefined && (held.value !== value || held.group !== group)) setHeld({ group, value })
  return value ?? (held.group === group ? held.value : undefined)
}

// useOnReturn loads a list that has a store of its own again when the user
// comes back to the tab.
export function useOnReturn(reload: () => void) {
  useEffect(() => onReturn(reload), [reload])
}
