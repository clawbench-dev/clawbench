const MAX_LENGTH = 32
const normalized = (name: string) => name.trim().toLowerCase()

export function memberNameError(name: string, otherNames: string[]): string {
  if (!name.trim()) return 'nameRequired'
  if (/\r|\n/.test(name)) return 'nameNewline'
  if (Array.from(name.trim()).length > MAX_LENGTH) return 'nameTooLong'
  if (otherNames.some(other => normalized(other) === normalized(name))) return 'nameDuplicate'
  return ''
}

export function defaultMemberName(agentName: string, existing: string[]): string {
  const base = agentName.trim().replace(/[\r\n]+/g, ' ')
  const used = new Set(existing.map(normalized))
  let name = Array.from(base).slice(0, MAX_LENGTH).join('')
  for (let n = 2; used.has(normalized(name)); n++) {
    const suffix = ` ${n}`
    name = Array.from(base).slice(0, MAX_LENGTH - suffix.length).join('') + suffix
  }
  return name
}
