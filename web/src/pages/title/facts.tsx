// Small facts about a title that are worked out from what the page already has.

import { Copy, ExternalLink } from 'lucide-react'
import type { ReactNode } from 'react'

import { copyText } from '@/lib/clipboard'
import { fmtBytes, fmtDate, fmtDuration, fmtIsoDate, pad2 } from '@/lib/format'
import { languageName, sourceNames, type Episode, type ItemDetail, type MediaFile, type Season } from '@/lib/types'
import { IconButton } from '@/ui/kit'
import { notify } from '@/ui/toast'

export function episodeCode(e: Episode, ordering: string) {
  if (ordering === 'absolute' && e.absolute_number) return `#${e.absolute_number}`
  if (ordering === 'dvd' && e.dvd_season != null && e.dvd_episode != null) return `S${pad2(e.dvd_season)}E${pad2(e.dvd_episode)}`
  return `S${pad2(e.season_number)}E${pad2(e.episode_number)}`
}

function today() {
  const d = new Date()
  return `${d.getFullYear()}-${pad2(d.getMonth() + 1)}-${pad2(d.getDate())}`
}

/** The episode to look forward to, and the latest one to have aired. Specials do not count. */
export function airings(seasons: Season[]): { next?: Episode; last?: Episode } {
  const now = today()
  const dated = seasons
    .filter((s) => s.season_number > 0)
    .flatMap((s) => s.episodes)
    .filter((e) => e.air_date)
    .sort((a, b) => a.air_date.localeCompare(b.air_date) || a.season_number - b.season_number || a.episode_number - b.episode_number)
  return { next: dated.find((e) => e.air_date >= now && e.status !== 'available'), last: dated.filter((e) => e.air_date < now || (e.air_date === now && e.status === 'available')).pop() }
}

/** What Marrow would search for: monitored, aired, not here and not already on its way. */
export const missingEpisodes = (d: ItemDetail, coming: Set<number>) => d.seasons.flatMap((s) => s.episodes).filter((e) => e.monitored && e.status === 'wanted' && !coming.has(e.id))

/** Bytes on disk. A file that holds two episodes is listed once for each, and counted once. */
export const sizeOf = (files: MediaFile[]) => [...new Map(files.map((f) => [f.storage_key, f.size_bytes])).values()].reduce((n, b) => n + b, 0)

/** "1080p WEB-DL · h264 · aac · GROUP · 1.2 GB" */
export const fileSummary = (f: MediaFile) =>
  [[f.resolution ? `${f.resolution}p` : '', f.source ? (sourceNames[f.source] ?? f.source) : ''].filter(Boolean).join(' '), f.codec, f.audio_codec, f.release_group, fmtBytes(f.size_bytes)].filter(Boolean).join(' · ')

/**
 * The folder a title lives in. Changing its library folder leaves its files
 * where they are, so the files are believed over what is planned.
 */
export function folderOf(d: ItemDetail): string {
  const planned = d.item.root_path ? [d.item.root_path.replace(/\/+$/, ''), d.item.folder].filter(Boolean).join('/') : ''
  if (d.files.length === 0 || (planned && d.files.every((f) => f.storage_key.startsWith(`${planned}/`)))) return planned
  const dirs = d.files.map((f) => f.storage_key.split('/').slice(0, -1))
  let common = dirs[0]
  for (const dir of dirs) {
    let n = 0
    while (n < common.length && common[n] === dir[n]) n++
    common = common.slice(0, n)
  }
  // With one season on disk, what the files share includes its folder.
  if (d.item.media_type === 'tv' && /^(season|series|s)[ ._-]?\d+$|^specials$/i.test(common[common.length - 1] ?? '')) common = common.slice(0, -1)
  return common.join('/')
}

export function languageOf(code: string): string {
  if (!code || code === 'xx') return ''
  if (code === 'cn') return 'Cantonese' // TMDB's own code
  try {
    return new Intl.DisplayNames(['en-GB'], { type: 'language', fallback: 'none' }).of(code) ?? languageName(code)
  } catch {
    return languageName(code)
  }
}

export function Fact({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0">
      <dt className="text-muted">{label}</dt>
      <dd className="font-medium">{children}</dd>
    </div>
  )
}

export function CopyButton({ text, label }: { text: string; label: string }) {
  return (
    <IconButton label={label} className="size-7! [&_svg]:size-3.5!" onClick={() => void copyText(text).then((done) => (done ? notify.success('Copied') : notify.error('Could not copy', 'Select the text and copy it by hand.')))}>
      <Copy />
    </IconButton>
  )
}

/** The title on the sites its ids come from. */
export function OutsideLinks({ item }: { item: ItemDetail['item'] }) {
  const tv = item.media_type === 'tv'
  const links = [
    item.tmdb_id && { name: 'TMDB', url: `https://www.themoviedb.org/${tv ? 'tv' : 'movie'}/${item.tmdb_id}` },
    item.imdb_id && { name: 'IMDb', url: `https://www.imdb.com/title/${encodeURIComponent(item.imdb_id)}/` },
    tv && item.tvdb_id && { name: 'TVDB', url: `https://www.thetvdb.com/dereferrer/series/${item.tvdb_id}` },
  ].filter((l) => !!l)
  if (links.length === 0) return null
  return (
    <ul aria-label="This title elsewhere" className="flex flex-wrap gap-x-4 gap-y-1 text-[13px]">
      {links.map((l) => (
        <li key={l.name}>
          <a href={l.url} target="_blank" rel="noreferrer noopener" className="inline-flex items-center gap-1 font-medium text-muted hover:text-ink hover:underline">
            {l.name}
            <ExternalLink className="size-3" aria-hidden />
            <span className="sr-only">(opens in a new tab)</span>
          </a>
        </li>
      ))}
    </ul>
  )
}

/** What opens underneath an episode: its story, and the file it came as. */
export function EpisodeDetail({ e, files, id }: { e: Episode; files: MediaFile[]; id: string }) {
  const when = fmtIsoDate(e.air_date, true)
  return (
    <div id={id} className="mt-2.5 mb-1 flex max-w-3xl flex-col gap-3 rounded-xl bg-ink/4 p-3.5 text-[13px]">
      <p className="leading-relaxed text-pretty text-ink/85">{e.overview || 'No description available.'}</p>
      <p className="text-xs text-muted">{[when ? `${e.air_date > today() ? 'Airs' : 'Aired'} ${when}` : 'No air date yet', fmtDuration(e.runtime_seconds)].filter(Boolean).join(' · ')}</p>
      {files.map((f) => (
        <div key={f.id} className="flex flex-col gap-1 border-t border-line pt-3 text-xs text-muted">
          <p className="font-mono break-all text-ink">{f.storage_key}</p>
          <p>{fileSummary(f)}</p>
          <FileOrigin f={f} />
        </div>
      ))}
    </div>
  )
}

/** Where a file came from, and when. */
export function FileOrigin({ f }: { f: MediaFile }) {
  if (!f.release_title && !f.created_at) return null
  return (
    <p className="text-xs break-words text-muted">
      {f.release_title && <span className="break-all">From {f.release_title}</span>}
      {f.release_title && f.created_at ? ' · ' : ''}
      {f.created_at ? `Added ${fmtDate(f.created_at)}` : ''}
    </p>
  )
}
