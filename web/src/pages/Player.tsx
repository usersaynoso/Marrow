// The built-in player. A file the browser can open as it stands is played
// directly; one in the wrong container (an MKV, say) is repackaged on the fly
// into HLS without re-encoding; anything the browser cannot decode at all is
// handed to a media server.

import { useQuery } from '@tanstack/react-query'
import Hls from 'hls.js'
import { ArrowLeft, ChevronDown, Download, ExternalLink, MonitorPlay, Play, RotateCcw, TriangleAlert } from 'lucide-react'
import { useCallback, useEffect, useId, useMemo, useRef, useState } from 'react'
import { Link, useNavigate, useParams, useSearchParams } from 'react-router'

import { downloadFile, useServerLinks } from '@/features/files'
import {
  NextCard,
  PlayerBar,
  ShortcutsDialog,
  SubtitleTiming,
  readPrefs,
  useFullScreen,
  useMediaSession,
  usePlayerKeys,
  useSay,
  useSubtitles,
  useVolumeAndSpeed,
  useWakeLock,
  writePrefs,
} from '@/features/playerKit'
import { savePosition, useRefreshWatched } from '@/features/watched'
import { api, errorMessage } from '@/lib/api'
import { fmtBytes, fmtClock, fmtDuration, pad2 } from '@/lib/format'
import { useMe } from '@/lib/session'
import { languageName, type SubtitleTrack } from '@/lib/types'
import { Button, ErrorNote, Field, Note, Panel, Select, Spinner, cx } from '@/ui/kit'
import { PageTitle } from '@/ui/title'

type Track = { index: number; codec: string; mime: string; language: string; title: string; channels: number; default: boolean }
export type Playback = {
  file_id: number
  media_item_id: number
  title: string
  size_bytes: number
  duration: number
  container: string
  direct_type: string
  video_codec: string
  video_mime: string
  width: number
  height: number
  hdr: string
  audio: Track[]
  can_remux: boolean
  probed: boolean
  storage: string
  remote: boolean
  metered: boolean
  encrypted: boolean
}
type Neighbour = { file_id: number; season_number: number; episode_number: number; title: string }
type Info = {
  playback: Playback
  subtitles: SubtitleTrack[] | null
  episode: { season_number: number; episode_number: number; title: string } | null
  previous: Neighbour | null
  next: Neighbour | null
  poster_url: string
  /** Where this person stopped last time, in seconds. */
  position: number | null
}
export type Mode = 'direct' | 'remux' | 'handoff'

const probe = typeof document === 'undefined' ? null : document.createElement('video')
const plays = (type: string) => !!probe && probe.canPlayType(type) !== ''
const mseTakes = (type: string) => typeof MediaSource !== 'undefined' && MediaSource.isTypeSupported(type)
export const nativeHLS = () => plays('application/vnd.apple.mpegurl')

const channelNames: Record<number, string> = { 1: 'mono', 2: 'stereo', 6: '5.1', 8: '7.1' }
export const trackLabel = (t: Track) => [languageName(t.language || 'und'), t.codec.toUpperCase(), channelNames[t.channels] ?? (t.channels ? `${t.channels} ch` : ''), t.title].filter(Boolean).join(' · ')

const episodeName = (e: { season_number: number; episode_number: number; title: string }) => `S${pad2(e.season_number)}E${pad2(e.episode_number)}${e.title ? ` ${e.title}` : ''}`

/** Decides how a file can be played in this browser, and why not when it cannot. */
export function plan(p: Playback, audio: number): { mode: Mode; why?: string } {
  const track = p.audio.find((t) => t.index === audio)
  const first = p.audio.find((t) => t.default) ?? p.audio[0]
  if (!p.probed) {
    // Without ffprobe Marrow knows only the container: try it and see.
    if (p.direct_type && plays(p.direct_type)) return { mode: 'direct' }
    return p.can_remux ? { mode: 'remux' } : { mode: 'handoff', why: 'This file is in a container browsers cannot open, and ffmpeg is not installed to repackage it.' }
  }
  const videoOK = !p.video_mime ? false : plays(`video/mp4; codecs="${p.video_mime}"`) || mseTakes(`video/mp4; codecs="${p.video_mime}"`) || (p.direct_type === 'video/webm' && plays(`video/webm; codecs="${p.video_mime}"`))
  if (!videoOK) return { mode: 'handoff', why: `This browser cannot decode the video (${p.video_codec.toUpperCase() || 'unknown codec'}${p.hdr ? `, ${p.hdr.toUpperCase()}` : ''}). Marrow never re-encodes, so a media server has to play it.` }
  const audioOK = (t?: Track) => !t || (!!t.mime && (plays(`audio/mp4; codecs="${t.mime}"`) || mseTakes(`audio/mp4; codecs="${t.mime}"`) || (p.direct_type === 'video/webm' && plays(`audio/webm; codecs="${t.mime}"`))))
  const chosen = track ?? first
  // A browser plays only the first audio track of a file it opens directly.
  if (p.direct_type && plays(p.direct_type) && chosen === first && audioOK(first)) return { mode: 'direct' }
  if (!audioOK(chosen)) {
    const other = p.audio.find(audioOK)
    return { mode: 'handoff', why: other ? `This browser cannot play that audio track (${chosen!.codec.toUpperCase()}). Choose another, or use a media server.` : `This browser cannot play the audio (${chosen!.codec.toUpperCase()}). Marrow never re-encodes, so a media server has to play it.` }
  }
  if (!p.can_remux) return { mode: 'handoff', why: 'This file needs repackaging to play in a browser, and ffmpeg is not installed.' }
  if (!nativeHLS() && !Hls.isSupported()) return { mode: 'handoff', why: 'This browser cannot play streamed video.' }
  return { mode: 'remux' }
}

/** The audio track in the language chosen last time, when this browser can play it. -1 leaves the file's own choice. */
function rememberedAudio(p: Playback): number {
  const language = readPrefs().audio
  const first = p.audio.find((t) => t.default) ?? p.audio[0]
  if (!language || !first || first.language === language) return -1
  return p.audio.find((t) => t.language === language && plan(p, t.index).mode !== 'handoff')?.index ?? -1
}

/** Where the video is now, in seconds of the file. It outlives the <video> element, which is replaced when the way of playing changes. */
export type Place = { file: number; at: number }

/**
 * Tells the server how far this has been played: every ten seconds, on
 * pausing, and when the page is left. Nothing is sent before it really plays.
 */
export function useSavedPlace(video: HTMLVideoElement | null, file: number, known: number, place: React.RefObject<Place>, onLeft: () => void, send = (at: number, length: number, ended: boolean) => savePosition(file, at, length, ended)) {
  const latest = useRef(send)
  latest.current = send
  const left = useRef(onLeft)
  left.current = onLeft
  useEffect(() => {
    if (!video) return
    const report = latest.current // of this video, even once another has taken over
    let played = false
    let over = false
    let sentAt = Date.now()
    let sent = -1
    const length = () => known || (Number.isFinite(video.duration) && video.duration) || 0
    const save = async (ended = false) => {
      const at = place.current.at
      if (!played || over || place.current.file !== file || (!ended && Math.abs(at - sent) < 1)) return
      sent = at
      sentAt = Date.now()
      over = ended
      await report(at, length(), ended)
    }
    const onPlaying = () => {
      played = true
      over = false
    }
    const onTime = () => {
      if (Date.now() - sentAt >= 10_000) void save()
    }
    const onPause = () => void save()
    const onEnded = () => void save(true)
    const onHide = () => {
      if (document.visibilityState === 'hidden') void save()
    }
    video.addEventListener('playing', onPlaying)
    video.addEventListener('timeupdate', onTime)
    video.addEventListener('pause', onPause)
    video.addEventListener('ended', onEnded)
    document.addEventListener('visibilitychange', onHide)
    window.addEventListener('pagehide', onPause)
    return () => {
      video.removeEventListener('playing', onPlaying)
      video.removeEventListener('timeupdate', onTime)
      video.removeEventListener('pause', onPause)
      video.removeEventListener('ended', onEnded)
      document.removeEventListener('visibilitychange', onHide)
      window.removeEventListener('pagehide', onPause)
      void save().then(() => left.current())
    }
  }, [video, file, known, place])
}

type VideoProps = {
  info: Info
  mode: 'direct' | 'remux'
  audio: number
  full: boolean
  /** Where to begin, and where it has got to. */
  place: React.RefObject<Place>
  /** Filled in with a way to move to any point of the file. */
  seek: React.RefObject<(to: number) => void>
  onVideo: (v: HTMLVideoElement | null) => void
  onFail: (msg: string) => void
}

function Video({ info, mode, audio, full, place, seek, onVideo, onFail }: VideoProps) {
  const ref = useRef<HTMLVideoElement>(null)
  const id = info.playback.file_id
  const length = info.playback.duration
  // A repackaging can begin part-way. Moving to somewhere it does not reach starts another from there.
  const [from, setFrom] = useState(() => ({ at: place.current.at, play: true }))
  const [starting, setStarting] = useState(mode === 'remux')
  const [catching, setCatching] = useState<number | null>(null)
  const restarted = useRef(0)

  useEffect(() => {
    const video = ref.current
    if (!video) return
    onVideo(video)
    return () => onVideo(null)
  }, [onVideo])

  useEffect(() => {
    const video = ref.current
    if (!video) return
    let hls: Hls | null = null
    let gone = false
    let ready = false // the clock means something: false while a source is being put in or taken out
    let begin = 0
    let target: number | null = null
    let settle: ReturnType<typeof setTimeout> | undefined
    const first = Math.max(0, length > 0 ? Math.min(from.at, length - 1) : from.at)
    const stop = () => {
      gone = true
      ready = false
      clearTimeout(settle)
      hls?.destroy()
      video.removeAttribute('src')
      video.load()
    }
    const restart = (at: number, play = !video.paused) => {
      place.current.at = at
      setFrom({ at, play })
    }
    // Without a way to begin there, wait for the repackaging to get there.
    const catchUp = (at: number) => {
      target = at
      video.pause()
      setCatching(at)
    }
    const reached = () => (video.seekable.length ? video.seekable.end(video.seekable.length - 1) : 0)
    const check = () => {
      if (target === null || reached() <= target) return
      video.currentTime = target
      target = null
      setCatching(null)
      void video.play().catch(() => {})
    }
    const onReady = () => {
      ready = true
    }
    const onTime = () => {
      check()
      if (ready && target === null && !video.seeking) place.current.at = video.currentTime
    }
    const onSeeking = () => {
      clearTimeout(settle)
      if (!ready || mode !== 'remux' || !hls || video.currentTime >= begin - 0.3) return
      // Before where this repackaging begins. Wait for a drag along the bar to finish.
      settle = setTimeout(() => restart(video.currentTime), 350)
    }
    const watching = setInterval(check, 1000)
    video.autoplay = from.play
    video.addEventListener('loadeddata', onReady)
    video.addEventListener('timeupdate', onTime)
    video.addEventListener('seeking', onSeeking)
    const unwatch = () => {
      clearInterval(watching)
      video.removeEventListener('loadeddata', onReady)
      video.removeEventListener('timeupdate', onTime)
      video.removeEventListener('seeking', onSeeking)
    }
    seek.current = (to) => {
      const at = Math.max(0, length > 0 ? Math.min(to, length - 1) : to)
      if (!ready && target === null) return
      if (mode === 'direct' || (at >= begin && at < reached())) {
        target = null
        setCatching(null)
        video.currentTime = at
      } else if (hls) restart(at)
      else catchUp(at)
    }

    if (mode === 'direct') {
      const onMeta = () => {
        if (first > 0) video.currentTime = first
      }
      video.addEventListener('loadedmetadata', onMeta)
      video.src = `/api/v1/files/${id}/stream`
      return () => {
        video.removeEventListener('loadedmetadata', onMeta)
        unwatch()
        stop()
      }
    }
    const own = !Hls.isSupported() // the browser plays HLS by itself
    setStarting(true)
    setCatching(null)
    api
      .post<{ url: string; start: number; reached: number }>(`/files/${id}/hls`, { ...(audio >= 0 ? { audio } : {}), start: own ? 0 : first })
      .then((s) => {
        if (gone) return
        setStarting(false)
        begin = s.start
        if (first > 0 && (own || (s.start === 0 && s.reached <= first))) {
          video.autoplay = false
          catchUp(first)
        }
        if (own) {
          video.src = s.url
          return
        }
        hls = new Hls({ startPosition: target === null ? Math.max(first, s.start) : 0, xhrSetup: (xhr) => xhr.setRequestHeader('X-Requested-With', 'marrow') })
        hls.on(Hls.Events.ERROR, (_e, data) => {
          if (!data.fatal) return
          if (data.type === Hls.ErrorTypes.MEDIA_ERROR) {
            hls?.recoverMediaError()
            return
          }
          // A session that sat idle is cleared away: carry on with a new one.
          if (data.response?.code === 410 && Date.now() - restarted.current > 15_000) {
            restarted.current = Date.now()
            restart(place.current.at)
            return
          }
          onFail(data.response?.code === 410 ? 'Playback stopped because it sat idle. Reload to start again.' : `Playback failed (${data.details}).`)
        })
        hls.loadSource(s.url)
        hls.attachMedia(video)
      })
      .catch((e) => !gone && onFail(errorMessage(e)))
    return () => {
      unwatch()
      stop()
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [id, mode, audio, from])
  const subs = (info.subtitles ?? []).filter((s) => s.playable)
  return (
    <div className={cx('relative w-full overflow-hidden bg-black', full ? 'h-full' : 'aspect-video rounded-2xl')}>
      <video ref={ref} className="size-full" controls autoPlay playsInline onError={() => mode === 'direct' && ref.current?.getAttribute('src') && onFail('The browser could not play this file directly.')}>
        {subs.map((s) => (
          <track key={s.id} data-id={s.id} kind={s.sdh ? 'captions' : 'subtitles'} src={`/api/v1/subtitles/${s.id}/vtt`} srcLang={s.language} label={`${languageName(s.language)}${s.forced ? ' (forced)' : ''}${s.sdh ? ' (SDH)' : ''}`} />
        ))}
      </video>
      {(starting || catching !== null) && (
        <div className="absolute inset-0 grid place-content-center justify-items-center gap-3 bg-black/60 p-4 text-center text-white">
          <Spinner className="text-white" />
          {catching !== null && <p className="max-w-sm text-[13px]">Marrow is still getting this file ready. It carries on from {fmtClock(catching)} as soon as it reaches it.</p>}
        </div>
      )}
    </div>
  )
}

/** What is being played and how, for those who like to know. */
function Details({ p, track, mode, video }: { p: Playback; track?: Track; mode: Mode; video: HTMLVideoElement | null }) {
  const [ahead, setAhead] = useState<number | null>(null)
  useEffect(() => {
    if (!video) {
      setAhead(null)
      return
    }
    const read = () => {
      const { buffered: b, currentTime: t } = video
      let end = t
      for (let i = 0; i < b.length; i++) if (b.start(i) <= t + 0.1 && b.end(i) > end) end = b.end(i)
      setAhead(end - t)
    }
    read()
    const timer = setInterval(read, 1000)
    return () => clearInterval(timer)
  }, [video])
  const rate = p.duration > 0 ? (p.size_bytes * 8) / p.duration / 1e6 : 0
  const rows: [string, string][] = [
    ['Picture', [p.height ? `${p.width}×${p.height}` : '', p.video_codec.toUpperCase(), p.hdr.toUpperCase()].filter(Boolean).join(' · ')],
    ['Sound', track ? trackLabel(track) : ''],
    ['File', [p.container.toUpperCase(), fmtBytes(p.size_bytes), fmtDuration(p.duration)].filter(Boolean).join(' · ')],
    ['Bit rate', rate ? `${rate.toFixed(rate < 10 ? 1 : 0)} Mbit/s on average` : ''],
    ['Kept on', p.storage],
    ['Playing', mode === 'handoff' ? '' : mode === 'direct' ? 'The file as it is' : 'Repackaged for the browser, not re-encoded'],
    ['Loaded ahead', ahead === null ? '' : ahead >= 1 ? `${Math.round(ahead)} s` : 'Nothing yet'],
  ]
  return (
    <Panel className="p-4">
      <dl className="grid gap-x-6 gap-y-3 text-[13px] sm:grid-cols-2 lg:grid-cols-3">
        {rows
          .filter(([, v]) => v)
          .map(([k, v]) => (
            <div key={k} className="min-w-0">
              <dt className="text-xs text-muted">{k}</dt>
              <dd className="font-medium break-words">{v}</dd>
            </div>
          ))}
      </dl>
    </Panel>
  )
}

/** What has been chosen for the file on screen. It starts afresh with each file. */
type Choices = {
  audio: number | null // null until one is picked by hand
  failed: string | null
  fallback: boolean // direct play failed: repackage instead
  begun: boolean
  offerNext: boolean
}
const fresh: Choices = { audio: null, failed: null, fallback: false, begun: false, offerNext: false }

export function Player() {
  const { id } = useParams()
  const [params, setParams] = useSearchParams()
  const navigate = useNavigate()
  const { can } = useMe()
  const refreshWatched = useRefreshWatched()
  // Read once for each visit: the saved place must be today's, and must not change under a playing video.
  const q = useQuery({ queryKey: ['playback', id], queryFn: () => api.get<Info>(`/files/${id}/playback`), retry: false, staleTime: Infinity, gcTime: 0 })
  const p = q.data?.playback

  const [stored, setStored] = useState({ id, ...fresh })
  const choices = stored.id === id ? stored : { id, ...fresh }
  const choose = useCallback((c: Partial<Choices>) => setStored((s) => ({ ...(s.id === id ? s : { id, ...fresh }), ...c })), [id])
  const { failed, fallback, offerNext } = choices

  const remembered = useMemo(() => (p ? rememberedAudio(p) : -1), [p])
  const audio = choices.audio ?? remembered
  const decided = useMemo(() => {
    if (!p) return null
    const d = plan(p, audio)
    if (d.mode === 'direct' && fallback) return p.can_remux ? { mode: 'remux' as Mode } : { mode: 'handoff' as Mode, why: 'The browser could not play this file, and ffmpeg is not installed to repackage it.' }
    return d
  }, [p, audio, fallback])
  const handoff = decided?.mode === 'handoff' || !!failed
  const links = useServerLinks(p?.media_item_id, handoff)

  const [video, setVideo] = useState<HTMLVideoElement | null>(null)

  // Following "Resume" from elsewhere has already answered the question, unless playing costs money.
  // So has ?t=SECONDS, which "Open the library copy" on the watch page gives.
  const t = params.get('t')
  const given = t !== null && t !== '' && Number(t) >= 0 && Number.isFinite(Number(t)) ? Number(t) : null
  const saved = given ?? q.data?.position ?? null
  const resume = saved !== null && (given !== null || params.get('resume') === '1')
  const place = useRef<Place>({ file: 0, at: 0 })
  if (p && place.current.file !== p.file_id) place.current = { file: p.file_id, at: resume ? saved : 0 }
  const asking = !!p && !handoff && !choices.begun && (p.metered || (saved !== null && !resume))
  const begin = (at: number) => {
    place.current.at = at
    choose({ begun: true })
  }

  // Once it is playing the place is kept as usual: loading the page again must not go back to ?t=.
  const placed = !!video && t !== null
  useEffect(() => {
    if (!placed) return
    choose({ begun: true })
    setParams((now) => (now.delete('t'), now), { replace: true })
  }, [placed, choose, setParams])

  const frame = useRef<HTMLDivElement>(null)
  const seek = useRef<(to: number) => void>(() => {})
  const [help, setHelp] = useState(false)
  const [details, setDetails] = useState(false)
  const detailsID = useId()
  const { say, said } = useSay()
  const { speed, setSpeed } = useVolumeAndSpeed(video)
  const subs = useMemo(() => (q.data?.subtitles ?? []).filter((s) => s.playable), [q.data])
  const subtitles = useSubtitles(video, subs)
  const full = useFullScreen(frame, video)
  useWakeLock(video)
  useSavedPlace(video, p?.file_id ?? 0, p?.duration ?? 0, place, refreshWatched)

  const ep = q.data?.episode ?? null
  const next = q.data?.next ?? null
  const go = (n: Neighbour | null | undefined) => (n ? () => navigate(`/play/${n.file_id}`, { replace: true }) : undefined)
  const goNext = go(next)
  const goPrevious = go(q.data?.previous)
  const seekBy = (s: number) => video && seek.current(video.currentTime + s)
  const closeHelp = useCallback(() => setHelp(false), [])
  usePlayerKeys(video, {
    seekBy,
    jumpTo: (part) => {
      const length = p?.duration || video?.duration || 0
      if (!Number.isFinite(length) || length <= 0) return
      seek.current(length * part)
      say(fmtClock(length * part))
    },
    fullScreen: full.toggle,
    subtitles: () => {
      const s = subtitles.toggle()
      say(s === undefined ? 'No subtitles' : s ? `Subtitles: ${languageName(s.language)}` : 'Subtitles off')
    },
    setSpeed,
    next: goNext,
    help: () => {
      // The list would open behind a full-screen picture.
      if (document.fullscreenElement) void document.exitFullscreen().catch(() => {})
      setHelp(true)
    },
    say,
  })
  useMediaSession(!!video, { title: ep ? episodeName(ep) : (p?.title ?? ''), artist: ep ? p?.title : undefined, poster: q.data?.poster_url }, { previous: goPrevious, next: goNext, seekBy })

  const hasNext = !!next
  useEffect(() => {
    if (!video || !hasNext) return
    const onEnded = () => {
      // Full screen on the video itself would hide the card.
      if (document.fullscreenElement === video) void document.exitFullscreen().catch(() => {})
      choose({ offerNext: true })
    }
    const onAgain = () => choose({ offerNext: false })
    video.addEventListener('ended', onEnded)
    video.addEventListener('playing', onAgain)
    return () => {
      video.removeEventListener('ended', onEnded)
      video.removeEventListener('playing', onAgain)
    }
  }, [video, hasNext, choose])

  if (q.error || (!q.isLoading && (!p || !decided))) return <ErrorNote>{q.error ? errorMessage(q.error) : 'That file is not in the library.'}</ErrorNote>

  const heading = !p ? '' : ep ? `${p.title} · ${episodeName(ep).replace(' ', ' · ')}` : p.title
  const track = p?.audio.find((t) => t.index === audio) ?? p?.audio.find((t) => t.default) ?? p?.audio[0]
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-4">
      {p && <PageTitle title={heading} />}
      <div className="flex h-9 items-center gap-3">
        {p && (
          <>
            <Link to={`/library/${p.media_item_id}`} className="grid size-9 shrink-0 place-items-center rounded-full border border-line text-muted hover:text-ink" aria-label="Back to the title">
              <ArrowLeft className="size-4" />
            </Link>
            <h1 className="min-w-0 flex-1 truncate text-lg font-semibold">{heading}</h1>
          </>
        )}
      </div>

      {/* The frame stays while files come and go, so full screen lasts from one episode to the next. */}
      <div ref={frame} className={cx('relative', full.on && 'grid h-full items-center bg-black')}>
        {!p || !decided ? (
          <div className="grid aspect-video place-items-center">
            <Spinner />
          </div>
        ) : handoff ? (
          <Panel className="flex flex-col items-start gap-4 p-6">
            <div className="flex items-start gap-3">
              <TriangleAlert className="mt-0.5 size-5 shrink-0 text-warn" />
              <div>
                <p className="font-medium">This one will not play in the browser</p>
                <p className="mt-1 text-[13px] text-muted">{failed ?? decided.why}</p>
              </div>
            </div>
            <div className="flex flex-wrap gap-2">
              {links.data?.map((l) => (
                <Button key={l.server + l.url} variant="primary" icon={<ExternalLink />} onClick={() => window.open(l.url, '_blank', 'noopener')}>
                  Open in {l.server}
                </Button>
              ))}
              <Button icon={<Download />} onClick={() => downloadFile(p.file_id)}>
                Download ({fmtBytes(p.size_bytes)})
              </Button>
              {failed && (
                <Button variant="quiet" onClick={() => choose({ failed: null, fallback: false })}>
                  Try again
                </Button>
              )}
            </div>
            {links.isLoading && <p className="text-xs text-muted">Looking for this title on your media servers...</p>}
            {links.data?.length === 0 && !p.encrypted && <p className="text-xs text-muted">Add Plex, Jellyfin or Emby under Settings &gt; Media servers and a link to this title appears here.</p>}
            {p.encrypted && <p className="text-xs text-muted">This file is encrypted on {p.storage}, so a media server cannot read it there either. Download it to watch elsewhere.</p>}
          </Panel>
        ) : asking ? (
          <Panel className="flex min-h-56 flex-col items-center justify-center gap-4 p-6 text-center sm:aspect-video">
            <MonitorPlay className="size-8 text-muted" />
            {saved !== null && <p className="text-sm font-medium">You stopped at {fmtClock(saved)}{p.duration > 0 && ` of ${fmtClock(p.duration)}`}.</p>}
            {p.metered && (
              <p className="max-w-md text-[13px] text-muted">
                This file is kept on {p.storage}, which may charge for downloads. Playing all of it fetches up to {fmtBytes(p.size_bytes)}.
              </p>
            )}
            <div className="flex flex-wrap justify-center gap-2.5">
              <Button autoFocus variant="primary" icon={<Play />} onClick={() => begin(saved ?? 0)}>
                {saved !== null ? `Resume from ${fmtClock(saved)}` : 'Play'}
              </Button>
              {saved !== null && (
                <Button icon={<RotateCcw />} onClick={() => begin(0)}>
                  Start again
                </Button>
              )}
            </div>
          </Panel>
        ) : (
          <Video
            key={`${p.file_id}:${decided.mode}:${audio}`}
            info={q.data!}
            mode={decided.mode as 'direct' | 'remux'}
            audio={audio}
            full={full.on}
            place={place}
            seek={seek}
            onVideo={setVideo}
            onFail={(msg) => (decided.mode === 'direct' && p.can_remux && !fallback ? choose({ fallback: true }) : choose({ failed: msg }))}
          />
        )}
        {said}
        {offerNext && next && !handoff && !asking && <NextCard key={next.file_id} label={episodeName(next)} onPlay={goNext!} onCancel={() => choose({ offerNext: false })} />}
      </div>

      {p && decided && (
        <>
          <PlayerBar video={video} speed={speed} setSpeed={setSpeed} full={full.on} onFull={full.toggle} onHelp={() => setHelp(true)} previous={goPrevious} next={goNext}>
            {subtitles.current && can('editor') && <SubtitleTiming key={subtitles.current.id} video={video} track={subtitles.current} />}
          </PlayerBar>
          <div className="flex flex-wrap items-end justify-between gap-4">
            {p.audio.length > 1 && (
              <Field label="Audio" className="min-w-64">
                <Select
                  value={track?.index ?? -1}
                  onChange={(e) => {
                    const picked = Number(e.target.value)
                    const language = p.audio.find((t) => t.index === picked)?.language
                    if (language && language !== 'und') writePrefs({ audio: language })
                    choose({ failed: null, audio: picked })
                  }}
                >
                  {p.audio.map((t) => (
                    <option key={t.index} value={t.index}>
                      {trackLabel(t)}
                    </option>
                  ))}
                </Select>
              </Field>
            )}
            <button type="button" aria-expanded={details} aria-controls={detailsID} onClick={() => setDetails(!details)} className="flex min-h-9 items-center gap-1.5 text-left text-xs text-muted hover:text-ink">
              <ChevronDown className={cx('size-4 shrink-0 transition-transform', !details && '-rotate-90')} aria-hidden />
              <span>
                <span className="font-semibold">Details</span>
                {!details && ` · ${[p.height ? `${p.width}×${p.height}` : '', p.video_codec.toUpperCase(), p.hdr.toUpperCase(), fmtBytes(p.size_bytes), handoff ? '' : decided.mode === 'direct' ? 'playing the file as it is' : 'repackaged for the browser, not re-encoded'].filter(Boolean).join(' · ')}`}
              </span>
            </button>
          </div>
          <div id={detailsID}>{details && <Details p={p} track={track} mode={handoff ? 'handoff' : decided.mode} video={video} />}</div>
          {decided.mode === 'remux' && !handoff && !asking && (
            <Note>
              The bar shows as much of this file as Marrow has repackaged so far.<span className="max-sm:hidden"> To go further than that, press a number key: 5 is half way, 9 is near the end.</span>
            </Note>
          )}
          {!p.probed && <Note tone="warn">ffprobe is not installed, so Marrow cannot tell in advance whether a file will play. Install ffmpeg for dependable playback.</Note>}
        </>
      )}
      <ShortcutsDialog open={help} onClose={closeHelp} />
    </div>
  )
}
