// What this person has watched and how far they have got: the ticks on a
// title's page, the row on Home, and the reports the player sends. It is kept
// against the film or episode, so it does not need a file on disk.

import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, CheckCheck, Circle, Play, X } from 'lucide-react'
import { Link } from 'react-router'

import { api, errorMessage } from '@/lib/api'
import { fmtClock, pad2 } from '@/lib/format'
import type { Episode, ItemDetail, MediaType, Season } from '@/lib/types'
import { homeBlocks } from '@/pages/Home'
import { itemSlots } from '@/pages/Item'
import { Button, IconButton, Section, cx } from '@/ui/kit'
import { Poster } from '@/ui/media'
import { notify } from '@/ui/toast'

type WatchedState = {
  watched: { episode_id: number | null; watched_at: number; source: string }[]
  positions: { episode_id: number | null; position: number; duration: number }[]
}

/** What the signed-in person has watched and begun in one title. */
export function useWatched(itemID: number) {
  return useQuery({ queryKey: ['watched', itemID], queryFn: () => api.get<WatchedState>(`/library/${itemID}/watched`), enabled: itemID > 0 })
}

/** The state of one episode, or of a film with episode null. */
export function useWatchedOne(itemID: number, episode: number | null) {
  const { data } = useWatched(itemID)
  return { watched: !!data?.watched.some((w) => w.episode_id === episode), position: data?.positions.find((p) => p.episode_id === episode) }
}

export function useRefreshWatched() {
  const qc = useQueryClient()
  return () => {
    void qc.invalidateQueries({ queryKey: ['watched'] })
    void qc.invalidateQueries({ queryKey: ['continue'] })
  }
}

/** Marks a film, or some episodes, as watched or not. */
export function useMarkWatched(itemID: number) {
  const refresh = useRefreshWatched()
  return useMutation({
    mutationFn: ({ watched, episodes }: { watched: boolean; episodes?: number[] }) => api.put(`/library/${itemID}/watched`, { watched, episode_ids: episodes ?? [] }),
    onSuccess: refresh,
    onError: (e) => notify.error('Could not change that', errorMessage(e)),
  })
}

/**
 * Reports how far a file has been played. It is allowed to outlive the page,
 * so the last place is kept when a tab is closed. A lost report does not
 * matter: another follows.
 */
export const savePosition = (fileID: number, position: number, duration: number, ended = false) => report(`/files/${fileID}/position`, { position, duration, ended })

/** The same for a film or episode that is still downloading, so has no file yet. */
export const saveItemPosition = (itemID: number, episode: number | null, position: number, duration: number, ended = false) => report(`/library/${itemID}/position`, { ...(episode ? { episode_id: episode } : {}), position, duration, ended })

const report = (path: string, body: object) =>
  fetch(`/api/v1${path}`, {
    method: 'PUT',
    credentials: 'same-origin',
    keepalive: true,
    headers: { 'X-Requested-With': 'marrow', 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  }).then(
    () => undefined,
    () => undefined,
  )

const part = (position: number, duration: number) => (duration > 0 ? Math.min(1, position / duration) : 0)

function Ring({ value }: { value: number }) {
  const r = 7
  const round = 2 * Math.PI * r
  return (
    <svg viewBox="0 0 18 18" fill="none" strokeWidth="2.5" aria-hidden className="-rotate-90">
      <circle cx="9" cy="9" r={r} className="stroke-ink/20" />
      <circle cx="9" cy="9" r={r} className="stroke-accent" strokeDasharray={`${value * round} ${round}`} />
    </svg>
  )
}

function EpisodeMark({ d, e }: { d: ItemDetail; e: Episode }) {
  const { watched, position } = useWatchedOne(d.item.id, e.id)
  const mark = useMarkWatched(d.item.id)
  // Nothing to say about an episode that has not aired.
  if (!watched && !position && e.status === 'unreleased') return null
  const name = `S${pad2(e.season_number)}E${pad2(e.episode_number)}`
  const label = watched
    ? `Watched. Mark ${name} as not watched`
    : position
      ? `Watched up to ${fmtClock(position.position)}. Mark ${name} as watched`
      : `Mark ${name} as watched`
  return (
    <IconButton label={label} aria-pressed={watched} disabled={mark.isPending} onClick={() => mark.mutate({ watched: !watched, episodes: [e.id] })} className={cx('max-sm:-mx-2 max-sm:size-7', !watched && !position && 'max-sm:hidden')}>
      {watched ? <Check className="text-good" /> : position ? <Ring value={part(position.position, position.duration)} /> : <Circle className="opacity-50" />}
    </IconButton>
  )
}

function SeasonMark({ d, s }: { d: ItemDetail; s: Season }) {
  const { data } = useWatched(d.item.id)
  const mark = useMarkWatched(d.item.id)
  const aired = s.episodes.filter((e) => e.status !== 'unreleased').map((e) => e.id)
  if (aired.length === 0) return null
  const seen = new Set(data?.watched.map((w) => w.episode_id))
  const all = aired.every((id) => seen.has(id))
  const name = s.season_number === 0 ? 'the specials' : `season ${s.season_number}`
  return (
    <IconButton label={all ? `Mark ${name} as not watched` : `Mark ${name} as watched`} aria-pressed={all} disabled={mark.isPending} onClick={() => mark.mutate({ watched: !all, episodes: aired })}>
      <CheckCheck className={cx(all && 'text-good')} />
    </IconButton>
  )
}

function FilmMark({ d }: { d: ItemDetail }) {
  const { watched } = useWatchedOne(d.item.id, null)
  const mark = useMarkWatched(d.item.id)
  return (
    <Button icon={<Check className={cx(watched && 'text-good')} />} aria-pressed={watched} loading={mark.isPending} onClick={() => mark.mutate({ watched: !watched })}>
      {watched ? 'Watched' : 'Mark as watched'}
    </Button>
  )
}

// ----------------------------------------------------------------- on Home

type PartWay = {
  media_item_id: number
  episode_id: number | null
  file_id: number
  media_type: MediaType
  title: string
  poster_url: string
  season_number: number | null
  episode_number: number | null
  episode_title: string
  position: number
  duration: number
}

function PartWayCard({ p }: { p: PartWay }) {
  const refresh = useRefreshWatched()
  const mark = useMarkWatched(p.media_item_id)
  const forget = useMutation({ mutationFn: () => api.del(`/library/${p.media_item_id}/position`), onSuccess: refresh, onError: (e) => notify.error('Could not change that', errorMessage(e)) })
  const code = p.season_number !== null && p.episode_number !== null ? `S${pad2(p.season_number)}E${pad2(p.episode_number)}` : ''
  const left = p.duration > p.position ? `${Math.max(1, Math.round((p.duration - p.position) / 60))}m left` : `At ${fmtClock(p.position)}`
  const busy = mark.isPending || forget.isPending
  return (
    <div className={cx('min-w-0', busy && 'opacity-50')}>
      <Link to={`/play/${p.file_id}?resume=1`} aria-label={`Resume ${p.title}${code ? ` ${code}` : ''} from ${fmtClock(p.position)}`} className="group block rounded-2xl focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-accent">
        <div className="relative overflow-hidden rounded-2xl">
          <Poster src={p.poster_url} title={p.title} type={p.media_type} className="transition-transform duration-200 group-hover:scale-[1.02]" />
          <span className="absolute inset-0 grid place-items-center">
            <span className="grid size-11 place-items-center rounded-full bg-black/60 text-white transition-transform group-hover:scale-110">
              <Play className="ml-0.5 size-5 fill-current" />
            </span>
          </span>
          {p.duration > 0 && (
            <span className="absolute inset-x-0 bottom-0 h-1.5 bg-black/60">
              <span className="block h-full bg-accent" style={{ width: `${part(p.position, p.duration) * 100}%` }} />
            </span>
          )}
        </div>
      </Link>
      <div className="mt-2 flex items-start gap-0.5">
        <div className="min-w-0 flex-1">
          <p className="truncate text-[13px] font-semibold" title={p.title}>
            {p.title}
          </p>
          <p className="truncate text-xs text-muted">{[code, left].filter(Boolean).join(' · ')}</p>
        </div>
        <IconButton label={`Mark ${p.title}${code ? ` ${code}` : ''} as watched`} disabled={busy} className="-mt-0.5 size-7 [&_svg]:size-4" onClick={() => mark.mutate({ watched: true, episodes: p.episode_id ? [p.episode_id] : [] })}>
          <Check />
        </IconButton>
        <IconButton label={`Forget where I was in ${p.title}`} disabled={busy} className="-mt-0.5 size-7 [&_svg]:size-4" onClick={() => forget.mutate()}>
          <X />
        </IconButton>
      </div>
    </div>
  )
}

function ContinueWatching() {
  const { data } = useQuery({ queryKey: ['continue'], queryFn: () => api.get<PartWay[]>('/watched/continue') })
  if (!data?.length) return null
  return (
    <Section title="Continue watching">
      <div className="grid grid-cols-[repeat(auto-fill,minmax(8.5rem,1fr))] gap-x-4 gap-y-6">
        {data.map((p) => (
          <PartWayCard key={p.media_item_id} p={p} />
        ))}
      </div>
    </Section>
  )
}
homeBlocks.push(ContinueWatching)

const prev = { ...itemSlots }
itemSlots.actions = (d) => (
  <>
    {prev.actions?.(d)}
    {d.item.media_type === 'movie' && <FilmMark d={d} />}
  </>
)
itemSlots.seasonActions = (d, s) => (
  <>
    <SeasonMark d={d} s={s} />
    {prev.seasonActions?.(d, s)}
  </>
)
itemSlots.episodeActions = (d, e) => (
  <>
    <EpisodeMark d={d} e={e} />
    {prev.episodeActions?.(d, e)}
  </>
)
