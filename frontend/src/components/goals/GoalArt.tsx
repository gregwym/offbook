// GoalArt is the small landscape at the top of a goal. Which one a goal gets
// follows its id, so it keeps it.
const SCENES = [
  {
    colors: ['#e0dcff', '#afa4fa', '#7665db', '#5341b0'],
    draw: ([, mid, near, front]: string[]) => (
      <>
        <path fill={mid} d="M0 46Q44 27 101 62T214 54T360 50V110H0Z" />
        <path fill={near} d="M0 63Q53 105 138 69T285 67T360 49V110H0Z" />
        <path fill={front} d="M0 94Q50 67 150 99T360 69V110H0Z" />
        <path fill="#fff" d="M302 45l-30 33h30zm4 5v28h15zm-39 31h59l-8 8h-43z" />
      </>
    ),
  },
  {
    colors: ['#ffecdd', '#fac795', '#ec8667', '#ae5766'],
    draw: ([, mid, near, front]: string[]) => (
      <>
        <path fill={mid} d="M0 80L65 49 122 71 198 38 269 60 299 56 360 86V110H0Z" />
        <path fill={near} d="M41 107L167 23 296 107Z" />
        <path fill="#fff7f0" d="M130 48l37-25 43 28-24-5-9 8-14-8-16 8-5-8z" />
        <path fill={front} d="M0 65Q72 60 149 85T360 63V110H0Z" />
        <path stroke="#fff" fill="none" strokeWidth="2" d="M72 28l5 3 5-3m6-8 5 3 5-3" />
      </>
    ),
  },
  {
    colors: ['#d5efed', '#95d8cf', '#3ca599', '#187772'],
    draw: ([, mid, near, front]: string[]) => (
      <>
        <path fill={mid} d="M0 65Q72 24 182 68T360 45V110H0Z" />
        <path fill={near} d="M0 57Q62 92 184 70T360 85V110H0Z" />
        <path fill="#fff" d="M116 56l32-25 32 25v37h-64z" />
        <path fill={front} d="M108 56l40-31 41 31h-11l-30-23-30 23zM140 69h14v22h-14zM123 60h10v10h-10zm39 0h10v10h-10z" />
        <path fill={front} d="M0 93Q162 106 264 69T360 61V110H0Z" />
      </>
    ),
  },
]

export function GoalArt({ id, className }: { id: number; className?: string }) {
  const { colors, draw } = SCENES[id % SCENES.length]
  return (
    <svg viewBox="0 0 360 110" preserveAspectRatio="xMidYMid slice" aria-hidden="true" className={`block w-full dark:brightness-90 ${className ?? ''}`}>
      <path fill={colors[0]} d="M0 0h360v110H0z" />
      <circle cx="254" cy="39" r="26" fill="#fff" opacity=".8" />
      <path d="M42 22h49m-24 6h51m69 8h25m85-12h28" stroke="#fff" strokeWidth="4" opacity=".8" strokeLinecap="round" />
      {draw(colors)}
    </svg>
  )
}
