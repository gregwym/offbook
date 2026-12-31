import { listImportActivity } from './imports'
import type { ImportActivity } from '../types/transaction'

type Job = {
  promise: Promise<ImportActivity>
  resolve: (value: ImportActivity | Promise<ImportActivity>) => void
  reject: (reason: unknown) => void
  invalidated: boolean
}

type Channel = {
  active: Job | null
  next: Job | null
}

const channels = new Map<number, Channel>()

function newJob(): Job {
  let resolve!: (value: ImportActivity | Promise<ImportActivity>) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<ImportActivity>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject, invalidated: false }
}

function channelFor(accountID: number): Channel {
  let channel = channels.get(accountID)
  if (!channel) {
    channel = { active: null, next: null }
    channels.set(accountID, channel)
  }
  return channel
}

function start(accountID: number, channel: Channel, job: Job) {
  channel.active = job
  listImportActivity(accountID).then(
    (activity) => {
      if (channel.active === job) channel.active = null
      if (job.invalidated) {
        pump(accountID, channel)
        return
      }
      job.resolve(activity)
      pump(accountID, channel)
    },
    (err) => {
      if (channel.active === job) channel.active = null
      if (job.invalidated) {
        pump(accountID, channel)
        return
      }
      job.reject(err)
      pump(accountID, channel)
    },
  )
}

function pump(accountID: number, channel: Channel) {
  if (channel.active || !channel.next) return
  const next = channel.next
  channel.next = null
  start(accountID, channel, next)
}

// requestImportActivity asks one account for its list, at most one request at
// a time. Callers asking at the same moment share the answer. `fresh` says an
// earlier answer is out of date (after a save, discard or return): it is not
// handed to anyone, and one new answer is fetched after it settles, with all
// callers that asked for a fresh list sharing that one answer.
export function requestImportActivity(accountID: number, opts: { fresh?: boolean } = {}): Promise<ImportActivity> {
  const channel = channelFor(accountID)
  if (channel.next) return channel.next.promise
  if (opts.fresh) {
    const next = newJob()
    channel.next = next
    if (channel.active) {
      const active = channel.active
      active.invalidated = true
      active.resolve(next.promise)
    } else {
      // Several places can react to the same change in one turn (the page
      // reminder and the dialog). Let them all join this fresh request first.
      Promise.resolve().then(() => {
        if (channel.next !== next || channel.active) return
        channel.next = null
        start(accountID, channel, next)
      })
    }
    return next.promise
  }
  if (channel.active) return channel.active.promise
  const job = newJob()
  start(accountID, channel, job)
  return job.promise
}
