type Place = { top: number; height: number }

// Where each visited address was scrolled to.
const places = new Map<string, Place>()

const PATIENCE = 5000
const MOVES = ['wheel', 'touchstart', 'pointerdown', 'keydown']

// keepScroll notes how far `box` is scrolled under `key` and first puts it back
// where that key had it. A page loads its content again, so it holds the place
// until the content is as long as it was, or the user moves. `source` is what
// the scroll events arrive on, for a page the window.
export function keepScroll(key: string, box: Element, source: EventTarget = box): () => void {
  const kept = places.get(key)
  const until = performance.now() + PATIENCE
  let frame = 0
  const note = () => { if (!frame) places.set(key, { top: box.scrollTop, height: box.scrollHeight }) }
  const release = () => {
    cancelAnimationFrame(frame)
    frame = 0
  }
  // Keep holding for a moment after the height looks right: cards that fill
  // in after the first render can change height above the resting point and
  // the browser's scroll anchoring would otherwise move it.
  let lastHeight = -1
  let steady = 0
  const hold = (at: Place) => {
    box.scrollTop = at.top
    const height = box.scrollHeight
    steady = height === lastHeight && height >= at.height ? steady + 1 : 0
    lastHeight = height
    frame = (height < at.height || steady < 30) && performance.now() < until ? requestAnimationFrame(() => hold(at)) : 0
  }
  if (kept) hold(kept)
  else note()

  source.addEventListener('scroll', note, { passive: true })
  for (const move of MOVES) window.addEventListener(move, release, { passive: true })
  return () => {
    release()
    source.removeEventListener('scroll', note)
    for (const move of MOVES) window.removeEventListener(move, release)
  }
}
