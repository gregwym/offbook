// Stands in for the browser's database (lib/deviceDatabase.ts), which the test
// environment lacks. It outlives a reset of the modules, as a reload does.
import type { Change } from '../lib/deviceDatabase'

const world = globalThis as unknown as { deviceRows?: Map<string, unknown> }
export const deviceRows = (world.deviceRows ??= new Map())

export const readRows = async () => structuredClone(deviceRows)

export const changeRows = async (name: string, decide: (row: unknown) => Change) => {
  const { clear, rows = [] } = decide(deviceRows.get(name))
  if (clear) deviceRows.clear()
  for (const [key, value] of rows) {
    if (value == null) deviceRows.delete(key)
    else deviceRows.set(key, structuredClone(value))
  }
}
