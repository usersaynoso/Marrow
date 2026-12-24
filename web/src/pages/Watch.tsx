// Plays a download that has not finished. Marrow puts the download in playing
// order, says when enough has arrived, and then the video is played in one of
// the library player's two ways: as it is (an MP4), or repackaged into HLS
// (nearly everything else). Both read a file that is still growing, so
// catching up with the download is a wait here and never the end of the film.

import { useMutation, useQuery } from '@tanstack/react-query'
import Hls from 'hls.js'
import { ArrowLeft, ChevronRight, Hourglass, Library, MonitorPlay, Play, RotateCcw, RotateCw, TriangleAlert } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState, type ReactNode, type RefObject } from 'react'
import { Link, Navigate, useNavigate, useParams, useSearchParams } from 'react-router'

import { PlayerBar, ShortcutsDialog, useFullScreen, useMediaSession, usePlayerKeys, useSay, useVolumeAndSpeed, useWakeLock } from '@/features/playerKit'
import { saveItemPosition, useRefreshWatched, useWatched } from '@/features/watched'
import { api, ApiError, errorMessage } from '@/lib/api'
import { fmtBytes, fmtClock, fmtDuration, pad2 } from '@/lib/format'
import { useTopic } from '@/lib/live'
import { plan, trackLabel, useSavedPlace, type Mode, type Place, type Playback } from '@/pages/Player'
import { Button, ErrorNote, Field, Note, Panel, Select, Spinner, cx } from '@/ui/kit'
import { PageTitle } from '@/ui/title'
import { notify } from '@/ui/toast'

type WatchStatus = {
  ready: boolean
  streamable: boolean
  name: string
  size: number
  sizeKnown: boolean
  complete: boolean
  downloaded: number
  reason: string
  /** No file is plainly the episode asked for. */
  unsure?: boolean
  /** Names to choose from when unsure, and still given once one was chosen. */
  files?: string[]
}
type Ep = { id?: number; season: number; episode: number; title: string }
type About = { media_item_id: number | null; title: string; release_title: string; poster_url: string; media_type: '' | 'movie' | 'tv'; status: string; episodes: Ep[]; file_id: number }

const code = (e: Ep) => `S${pad2(e.season)}E${pad2(e.episode)}`
const query = (e: Ep) => `?season=${e.season}&episode=${e.episode}`

/** Whether the browser takes these codecs repackaged. VP8 and Vorbis, for two, only live in a WebM. */
const fitsMP4 = (p: Playback) => typeof MediaSource !== 'undefined' && [p.video_mime, ...p.audio.map((t) => t.mime)].every((c) => !!c && MediaSource.isTypeSupported(`video/mp4; codecs="${c}"`))

// ------------------------------------------------------------------- video

/** Failures in a row, with nothing played in between, before giving up. */
const PATIENCE = 5
/** A direct connection that has given nothing for this long may be dead: reopen it. */
const DEAD_AFTER = 45_000
/** A file that has not even opened in the browser after this long is waiting for a part that is not here. */
const OPENS_WITHIN = 20_000

type VideoProps = {
  path: string // of the queue item's watch routes
  qs: string
  mode: 'direct' | 'remux'
  audio: number
  /** Where playback has got to. It outlives this component, so a change of method or track carries on from the same place. */
  place: RefObject<Place>
  full: boolean
  onVideo: (v: HTMLVideoElement | null) => void
  complete: boolean
  /** Direct playback can be swapped for repackaging if the file will not open. */
  canSwap: boolean
  onPlaying: () => void
  /** How far playback can skip, in seconds. Repackaged playback only. */
  onEdge: (seconds: number) => void
  onFail: (message: string) => void
}

function GrowingVideo({ path, qs, mode, audio, place, full, onVideo, complete, canSwap, onPlaying, onEdge, onFail }: VideoProps) {
  const ref = useRef<HTMLVideoElement>(null)
  const [busy, setBusy] = useState<'starting' | 'waiting' | null>('starting')
  const calls = useRef({ canSwap, onPlaying, onEdge, onFail })
  calls.current = { canSwap, onPlaying, onEdge, onFail }

  useEffect(() => {
    onVideo(ref.current)
    return () => onVideo(null)
  }, [onVideo])

  useEffect(() => {
    const video = ref.current
    if (!video) return
    let gone = false
    let hls: Hls | null = null
    let retry: ReturnType<typeof setTimeout> | undefined
    let slow: ReturnType<typeof setTimeout> | undefined
    let busySince = Date.now()
    let loading = true // the element's own position means nothing until it is back where it was
    let paused = false
    let played = false
    let failures = 0
    let failedAt = -1
    let mediaErrors = 0

    const fail = (message: string) => {
      if (gone) return
      gone = true
      calls.current.onFail(message)
    }
    const again = (message: string) => {
      if (gone) return
      if (place.current.at > failedAt + 1) failures = 0
      failedAt = place.current.at
      if (++failures > PATIENCE) return fail(message)
      begin(failures * 1000)
    }
    const begin = (delay = 0) => {
      loading = true
      busySince = Date.now()
      setBusy('starting')
      clearTimeout(retry)
      clearTimeout(slow)
      retry = setTimeout(() => void (mode === 'direct' ? direct() : remux()), delay)
    }

    const direct = () => {
      video.autoplay = !paused
      video.src = `/api/v1${path}/file${qs}`
      video.load()
    }

    /** Waits for a session that has just begun to reach a position, and returns where to start. */
    const reach = async (url: string, wanted: number) => {
      let total = 0
      for (let still = 0; still < 5 && !gone; ) {
        const text = await (await fetch(url, { credentials: 'same-origin' })).text()
        const now = [...text.matchAll(/#EXTINF:([\d.]+)/g)].reduce((sum, m) => sum + Number(m[1]), 0)
        if (now > wanted + 6 || text.includes('#EXT-X-ENDLIST')) return Math.min(wanted, now)
        still = now > total ? 0 : still + 1
        total = now
        await new Promise((r) => setTimeout(r, 1000))
      }
      return Math.min(wanted, Math.max(0, total - 1))
    }

    const remux = async () => {
      hls?.destroy()
      hls = null
      try {
        let url = ''
        while (!url) {
          const r = await api.post<{ ready: boolean; url: string }>(`${path}/hls${qs}`, audio >= 0 ? { audio } : {})
          if (gone) return
          if (r.ready) url = r.url
          else await new Promise((done) => setTimeout(done, 1000))
          if (gone) return
        }
        const start = place.current.at > 0 ? await reach(url, place.current.at) : 0
        if (gone) return
        if (start < place.current.at - 5) notify.info('The download has not got that far yet', `Playing from ${fmtClock(start)}.`)
        place.current.at = start
        video.autoplay = !paused
        if (!Hls.isSupported()) {
          video.src = url
          video.load()
          return
        }
        hls = new Hls({ startPosition: start, backBufferLength: 90, xhrSetup: (xhr) => xhr.setRequestHeader('X-Requested-With', 'marrow') })
        hls.on(Hls.Events.LEVEL_UPDATED, (_e, d) => calls.current.onEdge(d.details.edge))
        hls.on(Hls.Events.ERROR, (_e, data) => {
          if (gone || !data.fatal) return
          if (data.type === Hls.ErrorTypes.MEDIA_ERROR) {
            if (++mediaErrors > 3) fail(`The browser could not play the video (${data.details}).`)
            else hls?.recoverMediaError()
            return
          }
          // The session may have ended: idle too long, a restart, or a
          // cancelled download. Asking again starts another or says why not.
          again(`Playback failed (${data.details}).`)
        })
        hls.loadSource(url)
        hls.attachMedia(video)
      } catch (e) {
        // A refusal is final. Anything else may be the server restarting.
        if (e instanceof ApiError && (e.status < 500 || e.status === 507) && e.status !== 429) fail(errorMessage(e))
        else again(errorMessage(e))
      }
    }

    const on: Partial<Record<keyof HTMLMediaElementEventMap, () => void>> = {
      loadedmetadata: () => {
        if (place.current.at <= 0) loading = false
        else if (!hls) video.currentTime = place.current.at
      },
      seeked: () => {
        loading = false
      },
      timeupdate: () => {
        if (!loading) place.current.at = video.currentTime
      },
      play: () => {
        paused = false
      },
      pause: () => {
        if (!loading && !video.ended) paused = true
      },
      waiting: () => {
        busySince = Date.now()
        clearTimeout(slow)
        slow = setTimeout(() => setBusy((b) => b ?? 'waiting'), 600) // a quick skip needs no message
      },
      canplay: () => {
        clearTimeout(slow)
        setBusy(null)
      },
      playing: () => {
        played = true
        clearTimeout(slow)
        setBusy(null)
        calls.current.onPlaying()
      },
      error: () => {
        if (gone || hls) return // hls.js reports its own
        const kind = video.error?.code
        if (mode === 'direct' && !played && (kind === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED || kind === MediaError.MEDIA_ERR_DECODE)) fail('The browser could not play this file as it is.')
        else again('The connection to the video was lost.')
      },
    }
    const names = Object.keys(on) as (keyof HTMLMediaElementEventMap)[]
    for (const n of names) video.addEventListener(n, on[n]!)
    const watchdog = setInterval(() => {
      if (mode !== 'direct' || gone || video.readyState >= 3) return
      const waited = Date.now() - busySince
      if (!played && calls.current.canSwap && video.readyState === 0 && waited > OPENS_WITHIN) fail('The browser is waiting for a part of the file that has not arrived.')
      else if (waited > DEAD_AFTER && (!paused || video.readyState === 0)) begin()
    }, 5000)
    begin()
    return () => {
      gone = true
      clearInterval(watchdog)
      clearTimeout(retry)
      clearTimeout(slow)
      for (const n of names) video.removeEventListener(n, on[n]!)
      hls?.destroy()
      video.removeAttribute('src')
      video.load()
    }
  }, [path, qs, mode, audio, place])

  return (
    <div className={cx('relative w-full overflow-hidden bg-black', full ? 'h-full' : 'aspect-video rounded-2xl')}>
      <video ref={ref} className="size-full" controls playsInline />
      {busy === 'starting' && (
        <div className="pointer-events-none absolute inset-0 flex flex-col items-center justify-center gap-3 bg-black/60" role="status">
          <Spinner className="text-white" />
          <p className="text-[13px] text-white">Getting the video ready...</p>
        </div>
      )}
      {busy === 'waiting' && !complete && (
        <p className="pointer-events-none absolute top-4 left-1/2 w-max max-w-[90%] -translate-x-1/2 rounded-full bg-black/75 px-4 py-2 text-center text-[13px] text-white" role="status">
          Waiting for more of the download to arrive. It carries on by itself.
        </p>
      )}
    </div>
  )
}

// ---------------------------------------------------------------- the page

function Frame({ about, heading, children }: { about: About; heading: string; children: ReactNode }) {
  return (
    <div className="mx-auto flex max-w-6xl flex-col gap-4">
      <PageTitle title={heading} />
      <div className="flex items-center gap-3">
        <Link to={about.media_item_id ? `/library/${about.media_item_id}` : '/activity'} className="grid size-9 shrink-0 place-items-center rounded-full border border-line text-muted hover:text-ink" aria-label={about.media_item_id ? 'Back to the title' : 'Back to the queue'}>
          <ArrowLeft className="size-4" />
        </Link>
        <h1 className="min-w-0 flex-1 truncate text-lg font-semibold">{heading}</h1>
      </div>
      {children}
    </div>
  )
}

/** How much of the video is here. */
function Arrived({ st }: { st: WatchStatus }) {
  const share = st.complete ? 1 : st.size > 0 ? Math.min(1, st.downloaded / st.size) : 0
  const pct = Math.floor(share * 100)
  return (
    <div className="w-full">
      <div className="h-1.5 overflow-hidden rounded-full bg-ink/10" role="progressbar" aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100} aria-label="How much of the video has arrived">
        <div className="h-full rounded-full bg-accent transition-[width] duration-500" style={{ width: `${pct}%` }} />
      </div>
      <p className="mt-1 text-xs text-muted tabular-nums">{st.complete ? 'The whole video has arrived.' : st.size > 0 ? `${fmtBytes(st.downloaded)} of ${st.sizeKnown ? '' : 'about '}${fmtBytes(st.size)} has arrived (${pct}%)` : `${fmtBytes(st.downloaded)} has arrived`}</p>
    </div>
  )
}

function Message({ icon, title, children, actions }: { icon: ReactNode; title: string; children: ReactNode; actions?: ReactNode }) {
  return (
    <Panel className="flex flex-col items-start gap-4 p-6">
      <div className="flex w-full items-start gap-3">
        <span className="mt-0.5 shrink-0 [&_svg]:size-5">{icon}</span>
        <div className="min-w-0 flex-1">
          <p className="font-medium">{title}</p>
          <div className="mt-1 flex flex-col gap-3 text-[13px] text-muted">{children}</div>
        </div>
      </div>
      {actions && <div className="flex flex-wrap gap-2">{actions}</div>}
    </Panel>
  )
}

function WatchOne({ id, qs, episode, onChosen }: { id: string; qs: string; episode: [number, number] | null; onChosen: () => void }) {
  const navigate = useNavigate()
  const path = `/queue/${id}/watch`
  // Filed under "queue", so it is read again whenever the queue changes.
  const aboutQ = useQuery({ queryKey: ['queue', id, 'about', qs], queryFn: () => api.get<About>(`${path}/about${qs}`), retry: 1, refetchInterval: 15_000 })
  const about = aboutQ.data
  const [started, setStarted] = useState(false)
  const choosing = !!about && about.episodes.length > 1 && !episode
  const redirect = !!about?.file_id && !started

  // Before it can play, the download is put in playing order, and again now
  // and then in case its client was not ready to hear it.
  const order = useRef({ done: false, asked: 0 })
  const statusQ = useQuery({
    queryKey: ['watch', id, qs, 'status'],
    queryFn: async () => {
      const prepare = () => {
        order.current.asked = Date.now()
        return api.post<WatchStatus>(path + qs)
      }
      const due = !order.current.done && Date.now() - order.current.asked > 15_000
      let st = due ? await prepare() : await api.get<WatchStatus>(path + qs)
      if (st.ready && !order.current.done) {
        if (!due) st = await prepare()
        order.current.done = true
      }
      return st
    },
    enabled: !!about && !choosing && !redirect,
    retry: false,
    gcTime: 0,
    refetchInterval: (q) => (q.state.data?.complete && q.state.data.ready ? false : started ? 5000 : 2000),
  })
  const st = statusQ.data
  const playbackQ = useQuery({
    queryKey: ['watch', id, qs, 'playback'],
    queryFn: () => api.get<{ playback: Playback | null; direct_ready?: boolean }>(`${path}/playback${qs}`),
    enabled: !!st?.ready && !redirect,
    retry: 1,
    gcTime: 0,
    staleTime: Infinity,
    refetchInterval: (q) => (q.state.data?.playback || q.state.error ? false : 1500),
  })
  const p = playbackQ.data?.playback ?? null
  const directReady = !!playbackQ.data?.direct_ready

  const [audio, setAudio] = useState(-1)
  const [fallback, setFallback] = useState(false) // direct play failed: repackage instead
  const [failed, setFailed] = useState<string | null>(null)
  const [edge, setEdge] = useState(0)
  // Where it has got to, in seconds. There is no library file to number it by.
  const place = useRef<Place>({ file: 0, at: 0 })
  const decided = useMemo((): { mode: Mode; why?: string } | null => {
    if (!p) return null
    const d = plan(p, audio)
    // A browser reads to the end of most files before it starts them, and that
    // may be the last part to arrive. Repackaging needs only the start.
    if (d.mode === 'direct' && !directReady && p.can_remux && fitsMP4(p)) return { mode: 'remux' }
    if (d.mode === 'direct' && fallback) return p.can_remux ? { mode: 'remux' } : { mode: 'handoff', why: 'The browser could not play this file, and ffmpeg is not installed to repackage it.' }
    return d
  }, [p, directReady, audio, fallback])

  const choose = useMutation({
    mutationFn: (file: string) => api.post(`${path}/choose${qs}`, { file }),
    onSuccess: onChosen,
    onError: (e) => notify.error('Could not choose that file', errorMessage(e)),
  })

  const ep = !about ? null : episode ? (about.episodes.find((e) => e.season === episode[0] && e.episode === episode[1]) ?? { season: episode[0], episode: episode[1], title: '' }) : about.episodes.length === 1 ? about.episodes[0] : null
  const playing = !!p && !!decided && decided.mode !== 'handoff' && !failed

  // How far this person has got, kept against the film or episode as the
  // library player does, so either can carry on from the other.
  const itemID = about?.media_item_id ?? 0
  const known = itemID > 0 && (about?.media_type === 'movie' || !!ep?.id)
  const watched = useWatched(known ? itemID : 0)
  const refreshWatched = useRefreshWatched()
  const saved = known ? (watched.data?.positions.find((w) => w.episode_id === (ep?.id ?? null))?.position ?? null) : null
  const [begun, setBegun] = useState(false)
  const asking = playing && !begun && !started && (watched.isLoading || saved !== null)
  const begin = (seconds: number) => {
    place.current.at = seconds
    setBegun(true)
  }

  // What the library player has, on the same keys and buttons.
  const frame = useRef<HTMLDivElement>(null)
  const [video, setVideo] = useState<HTMLVideoElement | null>(null)
  const [help, setHelp] = useState(false)
  const closeHelp = useCallback(() => setHelp(false), [])
  const { say, said } = useSay()
  const { speed: rate, setSpeed: setRate } = useVolumeAndSpeed(video)
  const full = useFullScreen(frame, video)
  useWakeLock(video)
  // Without a length the server could not tell the end of the film from the end of what has arrived.
  useSavedPlace(known && p?.duration ? video : null, 0, p?.duration ?? 0, place, refreshWatched, (at, length, ended) => saveItemPosition(itemID, ep?.id ?? null, at, length, ended))
  const others = about?.episodes ?? []
  const index = ep ? others.findIndex((e) => e.season === ep.season && e.episode === ep.episode) : -1
  const go = (e?: Ep) => (e && index >= 0 ? () => navigate(`/watch/${id}${query(e)}`, { replace: true }) : undefined)
  const previous = go(others[index - 1])
  const next = go(others[index + 1])
  /** As far as it can go at the moment. Played as it is, a file can be entered anywhere and waits for that part. */
  const reached = () => (video?.seekable.length ? video.seekable.end(video.seekable.length - 1) : 0)
  const seekBy = (by: number) => {
    if (!video || !reached()) return
    const now = video.currentTime
    video.currentTime = by < 0 ? Math.max(0, now + by) : Math.max(now, Math.min(now + by, reached() - 1))
  }
  usePlayerKeys(video, {
    seekBy,
    jumpTo: (part) => {
      const to = (p?.duration || reached()) * part
      if (!video || !reached()) return
      if (to >= reached()) return say('That part has not arrived yet')
      video.currentTime = to
      say(fmtClock(to))
    },
    fullScreen: full.toggle,
    subtitles: () => say('No subtitles until it is in your library'),
    setSpeed: setRate,
    next,
    help: () => {
      // The list would open behind a full-screen picture.
      if (document.fullscreenElement) void document.exitFullscreen().catch(() => {})
      setHelp(true)
    },
    say,
  })
  const name = about?.title || about?.release_title || ''
  const episodeName = ep ? [code(ep), ep.title].filter(Boolean).join(' ') : ''
  useMediaSession(!!video, { title: episodeName || name, artist: ep ? name : undefined, poster: about?.poster_url }, { previous, next, seekBy })

  // Download speed arrives on the event stream.
  const [speed, setSpeed] = useState(0)
  useTopic(
    'queue',
    useCallback(
      (d: unknown) => {
        const e = d as { op?: string; id?: number; speed?: number }
        if (e.op === 'progress' && e.id === Number(id)) setSpeed(e.speed ?? 0)
      },
      [id],
    ),
  )

  if (aboutQ.isLoading)
    return (
      <div className="grid h-64 place-items-center">
        <Spinner />
      </div>
    )
  if (!about) return <ErrorNote>{errorMessage(aboutQ.error)}</ErrorNote>
  if (redirect) return <Navigate to={`/play/${about.file_id}`} replace />

  const heading = [about.title || about.release_title, ep && code(ep), ep?.title].filter(Boolean).join(' · ')

  if (choosing)
    return (
      <Frame about={about} heading={heading}>
        <p className="text-[13px] text-muted">This download holds several episodes. Choose one to watch, and Marrow asks for it first.</p>
        <Panel className="divide-y divide-line overflow-hidden">
          {about.episodes.map((e) => (
            <Link key={code(e)} to={`/watch/${id}${query(e)}`} className="flex items-center gap-3 px-4 py-3 text-[13px] hover:bg-ink/5">
              <span className="w-16 shrink-0 font-mono text-xs text-muted">{code(e)}</span>
              <span className="min-w-0 flex-1 truncate font-medium">{e.title || 'To be announced'}</span>
              <ChevronRight className="size-4 text-muted" />
            </Link>
          ))}
        </Panel>
      </Frame>
    )

  const retry = () => {
    setFailed(null)
    setFallback(false)
    order.current = { done: false, asked: 0 }
    void statusQ.refetch()
    if (playbackQ.error) void playbackQ.refetch()
  }
  const tryAgain = (
    <Button icon={<RotateCw />} onClick={retry}>
      Try again
    </Button>
  )
  // The position is read when the button is pressed, not when it is drawn.
  const openLibrary = () => navigate(`/play/${about.file_id}${place.current.at >= 1 ? `?t=${Math.floor(place.current.at)}` : ''}`)
  const inLibrary = !!about.file_id && (
    <Button variant="primary" icon={<Library />} onClick={openLibrary}>
      Play it from your library
    </Button>
  )

  // What is standing in the way, most final first.
  let body: ReactNode
  if (asking) {
    body = (
      <Panel className="flex min-h-56 flex-col items-center justify-center gap-4 p-6 text-center sm:aspect-video">
        {saved === null ? (
          <Spinner />
        ) : (
          <>
            <MonitorPlay className="size-8 text-muted" />
            <p className="text-sm font-medium">
              You stopped at {fmtClock(saved)}
              {p!.duration > 0 && ` of ${fmtClock(p!.duration)}`}.
            </p>
            <div className="flex flex-wrap justify-center gap-2.5">
              <Button autoFocus variant="primary" icon={<Play />} onClick={() => begin(saved)}>
                Resume from {fmtClock(saved)}
              </Button>
              <Button icon={<RotateCcw />} onClick={() => begin(0)}>
                Start again
              </Button>
            </div>
          </>
        )}
      </Panel>
    )
  } else if (playing) {
    body = (
      <div ref={frame} className={cx('relative', full.on && 'grid h-full items-center bg-black')}>
        {said}
        <GrowingVideo
          path={path}
          qs={qs}
          mode={decided.mode as 'direct' | 'remux'}
          audio={audio}
          place={place}
          full={full.on}
          onVideo={setVideo}
          complete={!!st?.complete}
          canSwap={p.can_remux && !fallback}
          onPlaying={() => setStarted(true)}
          onEdge={setEdge}
          onFail={(m) => (decided.mode === 'direct' && p.can_remux && !fallback ? setFallback(true) : setFailed(m))}
        />
      </div>
    )
  } else if (failed) {
    body = (
      <Message icon={<TriangleAlert className="text-warn" />} title="Playback stopped" actions={<>{inLibrary}{tryAgain}</>}>
        <p>{failed}</p>
      </Message>
    )
  } else if (decided?.mode === 'handoff') {
    body = (
      <Message icon={<TriangleAlert className="text-warn" />} title="This one will not play in the browser" actions={inLibrary}>
        <p>{decided.why}</p>
        {!about.file_id && <p>Leave it to download. Once it is in your library, this page opens the finished file, with links to your media servers.</p>}
      </Message>
    )
  } else if (statusQ.error || playbackQ.error) {
    body = (
      <Message icon={<TriangleAlert className="text-warn" />} title="This cannot be watched" actions={tryAgain}>
        <p>{errorMessage(statusQ.error ?? playbackQ.error)}</p>
      </Message>
    )
  } else if (st?.unsure) {
    body = (
      <Message icon={<TriangleAlert className="text-warn" />} title={st.reason}>
        {st.files?.length ? (
          <>
            <p>Choose the file to play, or another episode below.</p>
            <ul className="flex flex-col divide-y divide-line overflow-hidden rounded-xl border border-line">
              {st.files.map((f) => (
                <li key={f}>
                  <button type="button" disabled={choose.isPending} onClick={() => choose.mutate(f)} className="flex w-full items-center gap-3 px-3 py-2.5 text-left text-ink hover:bg-ink/5 disabled:opacity-50">
                    <span className="min-w-0 flex-1 break-all">{f}</span>
                    <ChevronRight className="size-4 shrink-0 text-muted" />
                  </button>
                </li>
              ))}
            </ul>
          </>
        ) : (
          <p>Its files have names that say nothing about what they are. It can be watched once it has finished and is in your library.</p>
        )}
      </Message>
    )
  } else if (st && !st.streamable) {
    body = (
      <Message icon={<Hourglass className="text-muted" />} title="This can be watched once it has finished">
        <p>{st.reason}</p>
        <Arrived st={st} />
        <p>Leave this page open and it starts by itself when it can.</p>
      </Message>
    )
  } else {
    body = (
      <Panel className="flex aspect-video flex-col items-center justify-center gap-4 p-6 text-center">
        <Spinner />
        <p className="font-medium">{st?.ready ? 'Reading the start of the video' : 'Waiting for the start of the video'}</p>
        <p className="max-w-md text-[13px] text-muted" role="status">
          {st?.reason || 'Marrow has asked for the start of the video first. It plays as soon as enough has arrived.'}
        </p>
        {st && (
          <div className="w-full max-w-md">
            <Arrived st={st} />
          </div>
        )}
      </Panel>
    )
  }

  const selected = audio >= 0 ? audio : ((p?.audio.find((t) => t.default) ?? p?.audio[0])?.index ?? -1)
  // How long to wait for the download to stay ahead to the end.
  const behind = playing && st && !st.complete && st.sizeKnown && speed > 0 && p.duration > 0 ? (st.size - st.downloaded) / speed - (p.duration - place.current.at) : 0
  return (
    <Frame about={about} heading={heading}>
      {body}
      {playing && !asking && <PlayerBar video={video} speed={rate} setSpeed={setRate} full={full.on} onFull={full.toggle} onHelp={() => setHelp(true)} previous={previous} next={next} />}
      {playing && !!about.file_id && (
        <div className="flex flex-wrap items-center gap-3 rounded-xl bg-good/12 px-3 py-2">
          <p className="min-w-0 flex-1 text-[13px]">This has finished and is now in your library. You can carry on watching here.</p>
          <Button size="sm" icon={<Library />} onClick={openLibrary}>
            Open the library copy
          </Button>
        </div>
      )}
      {playing && !st?.complete && statusQ.error && <Note tone="warn">Marrow has lost track of this download: {errorMessage(statusQ.error)}</Note>}
      {(about.episodes.length > 1 || (p && p.audio.length > 1) || (!st?.unsure && !!st?.files?.length)) && (
        <div className="flex flex-wrap items-end gap-4">
          {about.episodes.length > 1 && (
            <Field label="Episode" className="min-w-64">
              <Select value={ep ? query(ep) : ''} onChange={(e) => navigate(`/watch/${id}${e.target.value}`, { replace: true })}>
                {about.episodes.map((e) => (
                  <option key={code(e)} value={query(e)}>
                    {[code(e), e.title].filter(Boolean).join(' · ')}
                  </option>
                ))}
              </Select>
            </Field>
          )}
          {!st?.unsure && !!st?.files?.length && (
            <Field label="File, chosen by you" className="min-w-64">
              <Select value={st.name} disabled={choose.isPending} onChange={(e) => choose.mutate(e.target.value)}>
                {st.files.map((f) => (
                  <option key={f}>{f}</option>
                ))}
              </Select>
            </Field>
          )}
          {p && p.audio.length > 1 && (
            <Field label="Audio" className="min-w-64">
              <Select value={selected} onChange={(e) => (setFailed(null), setAudio(Number(e.target.value)))}>
                {p.audio.map((t) => (
                  <option key={t.index} value={t.index}>
                    {trackLabel(t)}
                  </option>
                ))}
              </Select>
            </Field>
          )}
        </div>
      )}
      {playing && st && (
        <>
          <Arrived st={st} />
          {!st.complete && decided.mode === 'remux' && edge > 0 && (
            <p className="text-xs text-muted tabular-nums">
              You can skip as far as {fmtClock(edge)}
              {p.duration > 0 ? ` of ${fmtClock(p.duration)}` : ''}. That moves on as more arrives.
            </p>
          )}
          {behind > 60 && <Note tone="warn">This is arriving more slowly than it plays, so expect some pauses. To watch without them, wait about {fmtDuration(behind)} first.</Note>}
        </>
      )}
      {st?.name && <p className="text-xs break-all text-muted">{[st.name, p?.height ? `${p.width}×${p.height}` : '', p?.video_codec.toUpperCase(), p?.hdr.toUpperCase(), !playing ? '' : decided.mode === 'direct' ? 'playing the file as it is' : 'repackaged for the browser, not re-encoded'].filter(Boolean).join(' · ')}</p>}
      <ShortcutsDialog open={help} onClose={closeHelp} />
    </Frame>
  )
}

export function Watch() {
  const { id = '' } = useParams()
  const [params] = useSearchParams()
  const season = params.get('season')
  const number = params.get('episode')
  const episode: [number, number] | null = season && number ? [Number(season), Number(number)] : null
  const qs = episode ? `?season=${encodeURIComponent(season!)}&episode=${encodeURIComponent(number!)}` : ''
  const [chosen, setChosen] = useState(0)
  // Another episode, or another file, is another page: nothing carries over.
  return <WatchOne key={`${id}${qs}#${chosen}`} id={id} qs={qs} episode={episode} onChosen={() => setChosen((n) => n + 1)} />
}
