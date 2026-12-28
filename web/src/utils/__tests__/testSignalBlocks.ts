/**
 * Test helpers for engine-internal cb-schedule blocks (see blockFence.ts). A block
 * must stand on its own lines, so each helper wraps the fence in newlines.
 */
export function blk(payload: Record<string, unknown>): string {
  return '\n```cb-schedule\n' + JSON.stringify(payload) + '\n```\n'
}
export function gmLit(targets: string[], privateFlag: boolean, parallel: boolean, text: string): string {
  const data: Record<string, unknown> = { targets }
  if (privateFlag) data.private = true
  if (parallel) data.mode = 'parallel'
  if (text !== '') data.text = text
  return blk({ schedule: 'group-mention', data })
}
export function gm(text: string, ...targets: string[]): string {
  return gmLit(targets, false, false, text)
}
export function gmPriv(text: string, ...targets: string[]): string {
  return gmLit(targets, true, false, text)
}
export function gmPar(text: string, ...targets: string[]): string {
  return gmLit(targets, false, true, text)
}
export const gEnd = blk({ schedule: 'group-end' })
export const gGoal = blk({ schedule: 'goal-satisfied' })
