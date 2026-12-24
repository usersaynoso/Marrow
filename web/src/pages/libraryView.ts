// What a library page is showing: which titles, in what order. The filters
// and the sort live in the address, so Back returns to the same view and a
// link can be shared. The sort and the layout are also kept in this browser,
// separately for films and series.

import { shownStatus, type ShownStatus } from '@/lib/status'
import type { LibraryRow, MediaType } from '@/lib/types'

export type SortKey = 'title' | 'added' | 'year' | 'release' | 'size' | 'missing' | 'status' | 'monitored' | 'preset'
export type Dir = 'asc' | 'desc'
export type Layout = 'posters' | 'table'

export type Filters = {
  q: string
  status: ShownStatus | ''
  monitored: 'yes' | 'no' | ''
  preset: string
  series: 'continuing' | 'ended' | ''
  missing: '1' | ''
  genre: string
  folder: string
}
export type View = Filters & { sort: SortKey; dir: Dir }
export type Prefs = { sort: SortKey; dir: Dir; layout: Layout }

export const noFilters: Filters = { q: '', status: '', monitored: '', preset: '', series: '', missing: '', genre: '', folder: '' }

export const statuses: { id: ShownStatus; label: string }[] = [
  { id: 'available', label: 'Available' },
  { id: 'wanted', label: 'Wanted' },
  { id: 'downloading', label: 'Downloading' },
  { id: 'partial', label: 'Partial' },
  { id: 'unreleased', label: 'Not released' },
  { id: 'unmonitored', label: 'Missing, unmonitored' },
]

type Sort = { label: string; first: Dir; asc: string; desc: string; tvOnly?: boolean }
export const sorts: Record<SortKey, Sort> = {
  title: { label: 'Title', first: 'asc', asc: 'A to Z', desc: 'Z to A' },
  added: { label: 'Date added', first: 'desc', asc: 'oldest first', desc: 'newest first' },
  year: { label: 'Year', first: 'desc', asc: 'oldest first', desc: 'newest first' },
  release: { label: 'Release date', first: 'desc', asc: 'oldest first', desc: 'newest first' },
  size: { label: 'Disk space', first: 'desc', asc: 'smallest first', desc: 'largest first' },
  missing: { label: 'Missing', first: 'desc', asc: 'fewest first', desc: 'most first', tvOnly: true },
  status: { label: 'Status', first: 'asc', asc: 'available first', desc: 'available last' },
  monitored: { label: 'Monitored', first: 'desc', asc: 'unmonitored first', desc: 'monitored first' },
  preset: { label: 'Preset', first: 'asc', asc: 'A to Z', desc: 'Z to A' },
}

export const sortsFor = (type: MediaType) => (Object.keys(sorts) as SortKey[]).filter((k) => type === 'tv' || !sorts[k].tvOnly)

const isDir = (v: unknown): v is Dir => v === 'asc' || v === 'desc'

// ------------------------------------------------------- kept in the browser

const prefsKey = (type: MediaType) => `marrow.library.${type}`

export function readPrefs(type: MediaType): Prefs {
  let saved: Partial<Prefs> = {}
  try {
    saved = (JSON.parse(localStorage.getItem(prefsKey(type)) ?? '{}') as Partial<Prefs> | null) ?? {}
  } catch {
    // Storage is unavailable or holds something else: start from the defaults.
  }
  const sort = sortsFor(type).find((k) => k === saved.sort) ?? 'title'
  return { sort, dir: sort === saved.sort && isDir(saved.dir) ? saved.dir : sorts[sort].first, layout: saved.layout === 'table' ? 'table' : 'posters' }
}

export function savePrefs(type: MediaType, prefs: Prefs) {
  try {
    localStorage.setItem(prefsKey(type), JSON.stringify(prefs))
  } catch {
    // The choice lasts for this visit only.
  }
}

// ------------------------------------------------------------- in the address

/** Reads a view from the address. Anything it does not recognise is ignored. */
export function readView(params: URLSearchParams, type: MediaType, prefs: Prefs): View {
  const get = (k: string) => params.get(k) ?? ''
  const monitored = get('monitored')
  const series = type === 'tv' ? get('series') : ''
  const sort = sortsFor(type).find((k) => k === get('sort'))
  const dir = get('dir')
  return {
    q: get('q'),
    status: statuses.find((s) => s.id === get('status'))?.id ?? '',
    monitored: monitored === 'yes' || monitored === 'no' ? monitored : '',
    preset: get('preset'),
    series: series === 'continuing' || series === 'ended' ? series : '',
    missing: type === 'tv' && get('missing') === '1' ? '1' : '',
    genre: get('genre'),
    folder: get('folder'),
    sort: sort ?? prefs.sort,
    dir: !sort ? prefs.dir : isDir(dir) ? dir : sorts[sort].first,
  }
}

/** The sort is always written, so a shared link looks the same to someone who usually sorts another way. */
export function writeView(v: View): URLSearchParams {
  const out = new URLSearchParams()
  for (const k of Object.keys(noFilters) as (keyof Filters)[]) if (v[k].trim()) out.set(k, v[k])
  out.set('sort', v.sort)
  if (v.dir !== sorts[v.sort].first) out.set('dir', v.dir)
  return out
}

// ------------------------------------------------------ filtering and sorting

export const presetKey = (r: LibraryRow) => String(r.preset_id ?? 'none')
export const folderKey = (r: LibraryRow) => (r.root_path ? `${r.storage_backend_id ?? ''}:${r.root_path}` : 'none')
export const seriesKey = (r: LibraryRow) => (r.series_status === 'ended' ? 'ended' : 'continuing')
export const monitoredKey = (r: LibraryRow) => (r.monitored ? 'yes' : 'no')

/** Lower case and without accents, so "amelie" finds "Amélie". */
const plain = (s: string) =>
  s
    .normalize('NFD')
    .replace(/\p{M}/gu, '')
    .toLowerCase()

// Worked out once for each row: a filter being typed asks for every title on every key.
const plainTitles = new WeakMap<LibraryRow, string>()
function plainTitle(r: LibraryRow): string {
  let t = plainTitles.get(r)
  if (t === undefined) plainTitles.set(r, (t = plain(r.title)))
  return t
}

const tests: Record<keyof Filters, (r: LibraryRow, want: string) => boolean> = {
  q: (r, want) => plainTitle(r).includes(want),
  status: (r, want) => shownStatus(r) === want,
  monitored: (r, want) => monitoredKey(r) === want,
  preset: (r, want) => presetKey(r) === want,
  series: (r, want) => seriesKey(r) === want,
  missing: (r) => r.episode_missing > 0,
  genre: (r, want) => r.genres.includes(want),
  folder: (r, want) => folderKey(r) === want,
}

/** The titles that pass every filter, leaving out `except`: the counts on a filter say what choosing it would show. */
export function filterRows(rows: LibraryRow[], f: Filters, except?: keyof Filters): LibraryRow[] {
  const on = (Object.keys(noFilters) as (keyof Filters)[]).filter((k) => k !== except && f[k].trim()).map((k) => ({ test: tests[k], want: k === 'q' ? plain(f.q.trim()) : f[k] }))
  return on.length === 0 ? rows : rows.filter((r) => on.every((c) => c.test(r, c.want)))
}

export function tally(rows: LibraryRow[], keys: (r: LibraryRow) => string | string[]): Map<string, number> {
  const out = new Map<string, number>()
  for (const r of rows) for (const k of [keys(r)].flat()) out.set(k, (out.get(k) ?? 0) + 1)
  return out
}

type PresetName = (id: number | null) => string
const sortValue: Record<Exclude<SortKey, 'title'>, (r: LibraryRow, presetName: PresetName) => number | string> = {
  added: (r) => r.added_at,
  year: (r) => r.year,
  release: (r) => r.release_date,
  size: (r) => r.size_bytes,
  missing: (r) => r.episode_missing,
  status: (r) => statuses.findIndex((s) => s.id === shownStatus(r)),
  monitored: (r) => Number(r.monitored),
  preset: (r, presetName) => presetName(r.preset_id).toLowerCase(),
}

/** The server answers in title order, which every other sort falls back on. Titles with no date or preset go last either way. */
export function sortRows(rows: LibraryRow[], sort: SortKey, dir: Dir, presetName: PresetName): LibraryRow[] {
  if (sort === 'title') return dir === 'asc' ? rows : [...rows].reverse()
  const value = sortValue[sort]
  const blankLast = sort === 'year' || sort === 'release' || sort === 'preset'
  const sign = dir === 'asc' ? 1 : -1
  return [...rows].sort((a, b) => {
    const x = value(a, presetName)
    const y = value(b, presetName)
    if (x === y) return 0
    if (blankLast && (!x || !y)) return x ? -1 : 1
    return x < y ? -sign : sign
  })
}
