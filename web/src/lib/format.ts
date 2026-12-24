const months = ['January', 'February', 'March', 'April', 'May', 'June', 'July', 'August', 'September', 'October', 'November', 'December']
const days = ['Sunday', 'Monday', 'Tuesday', 'Wednesday', 'Thursday', 'Friday', 'Saturday']

function ordinal(n: number): string {
  const t = n % 100
  if (t >= 11 && t <= 13) return `${n}th`
  return `${n}${['th', 'st', 'nd', 'rd'][n % 10] ?? 'th'}`
}

function long(d: Date, weekday: boolean): string {
  const base = `the ${ordinal(d.getDate())} of ${months[d.getMonth()]} ${d.getFullYear()}`
  return weekday ? `${days[d.getDay()]} ${base}` : base
}

/** Unix seconds as "the 15th of December 2026". */
export const fmtDate = (unix: number | null | undefined) => (unix ? long(new Date(unix * 1000), false) : '')

/** Unix seconds as "15 Dec 2026", for table columns. */
export function fmtDateShort(unix: number | null | undefined): string {
  if (!unix) return ''
  const d = new Date(unix * 1000)
  return `${d.getDate()} ${months[d.getMonth()].slice(0, 3)} ${d.getFullYear()}`
}

/** Unix seconds as "the 15th of December 2026 at 14:05". */
export function fmtDateTime(unix: number | null | undefined): string {
  if (!unix) return ''
  const d = new Date(unix * 1000)
  return `${long(d, false)} at ${String(d.getHours()).padStart(2, '0')}:${String(d.getMinutes()).padStart(2, '0')}`
}

/** An ISO date (2026-12-15) as "Tuesday the 15th of December 2026". */
export function fmtIsoDate(iso: string | null | undefined, weekday = false): string {
  if (!iso || iso.length < 10) return ''
  const [y, m, d] = iso.slice(0, 10).split('-').map(Number)
  if (!y || !m || !d) return ''
  return long(new Date(y, m - 1, d), weekday)
}

const units = ['B', 'KB', 'MB', 'GB', 'TB']
export function fmtBytes(n: number | null | undefined): string {
  if (!n || n <= 0) return '0 B'
  const i = Math.min(units.length - 1, Math.floor(Math.log(n) / Math.log(1024)))
  const v = n / 1024 ** i
  return `${v >= 100 || i === 0 ? v.toFixed(0) : v.toFixed(v >= 10 ? 1 : 2)} ${units[i]}`
}

export function fmtDuration(seconds: number | null | undefined): string {
  if (!seconds) return ''
  const h = Math.floor(seconds / 3600)
  const m = Math.round((seconds % 3600) / 60)
  return h > 0 ? `${h}h ${m}m` : `${m}m`
}

/** A place in a film: "41:12", or "1:02:09" past the hour. */
export function fmtClock(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds))
  const h = Math.floor(s / 3600)
  return `${h > 0 ? `${h}:` : ''}${h > 0 ? pad2(Math.floor(s / 60) % 60) : Math.floor(s / 60)}:${pad2(s % 60)}`
}

export function fmtAgo(unix: number | null | undefined): string {
  if (!unix) return 'never'
  const s = Math.max(0, Date.now() / 1000 - unix)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)}m ago`
  if (s < 86400) return `${Math.floor(s / 3600)}h ago`
  return `${Math.floor(s / 86400)}d ago`
}

export function fmtIn(unix: number | null | undefined): string {
  if (!unix) return ''
  const s = unix - Date.now() / 1000
  if (s <= 0) return 'now'
  if (s < 60) return 'in under a minute'
  if (s < 3600) return `in ${Math.round(s / 60)}m`
  if (s < 86400) return `in ${Math.round(s / 3600)}h`
  return `in ${Math.round(s / 86400)}d`
}

export const pad2 = (n: number) => String(n).padStart(2, '0')
