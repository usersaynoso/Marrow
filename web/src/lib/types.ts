export type MediaType = 'movie' | 'tv'

export type LadderStep = { resolution: number; source: string }
export type HardBlocks = { cam: boolean; ts: boolean; scr: boolean; passworded: boolean; fakes: boolean; dead: boolean; hardsub: boolean }
export type TieBreakers = { size: 'smallest' | 'largest' | 'none'; codec_efficiency: boolean; audio_efficiency: boolean; health: boolean; trusted_groups: string[]; avoid_groups: string[]; smaller_replaces?: boolean }
export type Preset = {
  id: number
  name: string
  is_builtin: boolean
  max_gb_per_hour: number | null
  min_bytes: number | null
  max_bytes: number | null
  audio_pref: 'original' | 'preferred_dub' | 'multi_audio' | 'fallback_original'
  preferred_language: string
  upgrade_enabled: boolean
  upgrade_cutoff_tier: number
  hard_blocks: HardBlocks
  tie_breakers: TieBreakers
  ladder: LadderStep[]
}

export type RootFolder = { id: number; storage_backend_id: number; path: string; media_type: MediaType; backend_name: string; backend_kind: string }
export type LibraryDefault = { preset_id: number | null; storage_backend_id: number | null; root_path: string }
export type LibraryOptions = {
  roots: RootFolder[]
  presets: Preset[]
  defaults: { movie: LibraryDefault; tv: LibraryDefault }
  monitor_modes: string[]
  orderings: string[]
  metadata_configured: boolean
}

export type LibraryRow = {
  id: number
  media_type: MediaType
  tmdb_id: number | null
  title: string
  year: number
  poster_url: string
  status: ItemStatus
  monitored: boolean
  preset_id: number | null
  runtime_seconds: number
  release_date: string
  series_status: string
  added_at: number
  episode_count: number
  episode_have: number
  /** Aired, and not here. Specials and episodes still to come are left out. */
  episode_missing: number
  size_bytes: number
  root_path: string
  storage_backend_id: number | null
  genres: string[]
}

export type ItemStatus = 'wanted' | 'downloading' | 'available' | 'partial' | 'unreleased'

export type Episode = {
  id: number
  season_number: number
  episode_number: number
  dvd_season: number | null
  dvd_episode: number | null
  absolute_number: number | null
  title: string
  overview: string
  air_date: string
  runtime_seconds: number
  monitored: boolean
  status: 'wanted' | 'available' | 'unreleased'
}
export type Season = { id: number; season_number: number; title: string; monitored: boolean; episodes: Episode[] }
export type MediaFile = {
  id: number
  episode_id: number | null
  storage_key: string
  size_bytes: number
  container: string
  codec: string
  audio_codec: string
  resolution: number
  source: string
  release_group: string
  release_title: string
  duration_seconds: number
  /** When it came into the library. */
  created_at?: number
  /** Marrow downloaded it, so its release can be blocked. */
  grabbed: boolean
}
export type ItemDetail = {
  item: LibraryRow & {
    overview: string
    backdrop_url: string
    imdb_id: string
    tvdb_id: number | null
    original_title: string
    original_language: string
    digital_date: string
    physical_date: string
    root_path: string
    folder: string
    storage_backend_id: number | null
    monitor_mode: string
    ordering_type: string
    season_packs_first: boolean
    specials_enabled: boolean
    genres: string[]
    aliases: string[]
    last_search_at: number | null
  }
  seasons: Season[]
  files: MediaFile[]
  history: { id: number; event: string; release_title: string; size_bytes: number; score: number; details: string; created_at: number }[]
}

export type Discovered = {
  media_type: MediaType
  tmdb_id: number
  title: string
  original_title: string
  year: number
  overview: string
  poster_url: string
  backdrop_url: string
  release_date: string
  rating: number
  library_id: number | null
  library_status: ItemStatus | null
  library_monitored: boolean | null
  library_ended: boolean | null
  request_status: string | null
  excluded: boolean
}

export type MediaRequest = {
  id: number
  user_id: number
  media_type: MediaType
  tmdb_id: number
  title: string
  year: number
  poster_url: string
  seasons: number[]
  status: 'pending' | 'approved' | 'denied' | 'available' | 'failed'
  media_item_id: number | null
  note: string
  created_at: number
  requested_by: string
  library_status: ItemStatus | null
}

export type Tile = {
  id: number
  title: string
  url: string
  icon: string
  category: string
  embed: boolean
  health_url: string
  min_role: string
  position: number
  health_status: 'up' | 'down' | 'unknown'
  health_latency_ms: number
  health_checked_at: number | null
}

export const sourceNames: Record<string, string> = {
  any: 'Any source',
  dvd: 'DVD',
  hdtv: 'HDTV',
  webrip: 'WEBRip',
  webdl: 'WEB-DL',
  bluray: 'BluRay',
  remux: 'Remux',
  cam: 'CAM',
  ts: 'Telesync',
  scr: 'Screener',
}

export const stepName = (s: LadderStep) => `${s.resolution ? `${s.resolution}p` : 'Any resolution'} ${sourceNames[s.source] ?? s.source}`

export const monitorModeNames: Record<string, string> = {
  all: 'All episodes',
  future: 'Future episodes only',
  missing: 'Missing episodes',
  existing: 'Episodes already on disk',
  first_season: 'First season',
  latest_season: 'Latest season',
  pilot: 'Pilot only',
  none: 'Nothing',
}

export const orderingNames: Record<string, string> = { aired: 'Aired order', dvd: 'DVD order', absolute: 'Absolute numbering' }

export const languages: [string, string][] = [
  ['en', 'English'], ['fr', 'French'], ['de', 'German'], ['es', 'Spanish'], ['it', 'Italian'], ['pt', 'Portuguese'], ['nl', 'Dutch'], ['pl', 'Polish'],
  ['ru', 'Russian'], ['ja', 'Japanese'], ['ko', 'Korean'], ['zh', 'Chinese'], ['hi', 'Hindi'], ['sv', 'Swedish'], ['da', 'Danish'], ['no', 'Norwegian'],
  ['fi', 'Finnish'], ['tr', 'Turkish'], ['cs', 'Czech'], ['hu', 'Hungarian'], ['el', 'Greek'], ['he', 'Hebrew'], ['ar', 'Arabic'], ['uk', 'Ukrainian'],
]

// ---- downloads

export type Decision = { accepted: boolean; rejections: string[] | null; tier: number; score: number; breakdown: { label: string; points: number }[] | null; min_bytes: number; max_bytes: number }
export type Candidate = {
  token: string
  title: string
  indexer: string
  protocol: 'torrent' | 'usenet'
  size_bytes: number
  seeders: number | null
  leechers: number | null
  grabs: number
  published: string
  info_url?: string
  episode_ids: number[]
  blocked: boolean
  decision: Decision
  parsed: { resolution?: number; source?: string; codec?: string; audio?: string; group?: string; languages?: string[]; season_pack?: boolean; hdr?: string }
}
export type QueueItem = {
  id: number
  media_item_id: number | null
  episode_ids: number[] | null
  /** Which episodes it is for: "S02E05", or "Season 2" for a pack. Empty for a film. */
  episode_label: string
  release_title: string
  protocol: string
  size_bytes: number
  score: number
  status: 'queued' | 'downloading' | 'completed' | 'importing' | 'imported' | 'failed' | 'quarantined' | 'stalled'
  /** Held in its download client. Only means something while the download is still active. */
  paused: boolean
  client_id: number | null
  progress: number
  quarantine_reason: string
  error: string
  stalled_since: number | null
  added_at: number
  updated_at: number
  item_title: string | null
  media_type: string | null
  client_name: string | null
  /** What the download client calls the job: a torrent hash or an NZB id. May be empty. */
  client_item_id: string
  client_kind: string | null
  indexer_name: string | null
  /** Bytes a second and seconds left, as last heard from the download client. */
  speed: number | null
  eta: number | null
}
export type HistoryRow = { id: number; media_item_id: number | null; event: string; release_title: string; size_bytes: number; score: number; details: Record<string, unknown> | null; created_at: number; item_title: string | null; episode_label: string; can_block: boolean; blocked: boolean; /** An import whose file has since left the library. */ gone: boolean; /** A removed file that is still in the trash, so it can be put back. */ in_trash: boolean }
export type SubtitleTrack = { id: number; media_file_id: number; language: string; format: string; forced: boolean; sdh: boolean; origin: string; provider: string; offset_ms: number; match_score: number; playable: boolean }
export const languageName = (code: string) => languages.find(([c]) => c === code)?.[1] ?? (code === 'und' ? 'Unknown' : code.toUpperCase())
