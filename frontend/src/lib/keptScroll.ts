type Place = { top: number; height: number }

// Where each visited place was scrolled to. A place is a history entry, which
// keeps its place when the address is replaced, or a page a tab led back to,
// which takes the place that page had.
const places = new Map<string, Place>()
const placeOf = new Map<string, string>()
const lastOn = new Map<string, string>()

// The place whose page was not long enough yet when its address was replaced.
let unfinished: string | null = null

const PATIENCE = 5000
const MOVES = ['wheel', 'touchstart', 'pointerdown', 'keydown']

// BACK_TO_TAB is the state of a link that leads back to a page as it was left,
// such as a tab.
export const BACK_TO_TAB = { tab: true }
export const isBackToTab = (state: unknown) => (state as { tab?: boolean } | null)?.tab === true

// visitPlace names the place of a history entry. `replaced` is the entry on
// the same page whose address it took over.
export function visitPlace(entry: string, page: string, { back, replaced }: { back: boolean; replaced?: string }): string {
  let place = placeOf.get(entry)
  if (!place) {
    place = (replaced && placeOf.get(replaced)) ?? (back ? lastOn.get(page) : undefined) ?? entry
    placeOf.set(entry, place)
  }
  lastOn.set(page, place)
  return place
}

// forgetPlaces is for a change of user: their pages start at the top.
export function forgetPlaces() {
  places.clear()
  placeOf.clear()
  lastOn.clear()
}

// keepScroll notes how far `box` is scrolled under `key` and first puts it back
// where that key had it. A page loads its content again, so it holds the place
// until the content is as long as it was, or the user moves. A page whose parts
// arrive one by one can be that long and then change again, so it carries
// `data-filling` until the last part is in. `source` is what the scroll events
// arrive on, for a page the window. A page that stayed open while only its address
// was replaced (`stayed`) is where the user has it, unless it was still on its
// way to its place.
export function keepScroll(key: string, box: Element, source: EventTarget = box, stayed = false): () => void {
  const kept = stayed && unfinished !== key ? undefined : places.get(key)
  const until = performance.now() + PATIENCE
  let frame = 0
  const note = () => { if (!frame) places.set(key, { top: box.scrollTop, height: box.scrollHeight }) }
  const release = () => {
    cancelAnimationFrame(frame)
    frame = 0
  }
  const hold = (at: Place) => {
    box.scrollTop = at.top
    const loading = box.scrollHeight < at.height || document.querySelector('[data-filling]') != null
    frame = loading && performance.now() < until ? requestAnimationFrame(() => hold(at)) : 0
  }
  if (kept) hold(kept)
  else note()

  source.addEventListener('scroll', note, { passive: true })
  for (const move of MOVES) window.addEventListener(move, release, { passive: true })
  return () => {
    unfinished = frame ? key : null
    release()
    source.removeEventListener('scroll', note)
    for (const move of MOVES) window.removeEventListener(move, release)
  }
}
