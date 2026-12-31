type Place = { top: number; height: number }

// Where each visited address was scrolled to.
const places = new Map<string, Place>()

const PATIENCE = 5000
const MOVES = ['wheel', 'touchstart', 'pointerdown', 'keydown']

// keepScroll notes how far `box` is scrolled under `key` and first puts it back
// where that key had it. A page loads its content again, so it holds the place
// until the content is as long as it was, or the user moves. A page whose parts
// arrive one by one can be that long and then change again, so it carries
// `data-filling` until the last part is in. `source` is what the scroll events
// arrive on, for a page the window.
export function keepScroll(key: string, box: Element, source: EventTarget = box): () => void {
  const kept = places.get(key)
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
    release()
    source.removeEventListener('scroll', note)
    for (const move of MOVES) window.removeEventListener(move, release)
  }
}
