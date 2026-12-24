import { ArchiveRestore, BellRing, Captions, CircleCheck, Database, Globe, HeartPulse, Import, FolderTree, MonitorPlay, Trash2, HardDriveDownload, Info, Radar, Inbox, KeyRound, LayoutGrid, ListPlus, ListTodo, ScrollText, SlidersHorizontal, UserRound, Users, type LucideIcon } from 'lucide-react'
import type { ComponentType } from 'react'

import type { Role } from '@/lib/api'

import { About } from './About'
import { Account } from './Account'
import { Audit } from './Audit'
import { AuthSettings } from './AuthSettings'
import { DownloadClients, Indexers, SubtitleSettings } from './Downloads'
import { Metadata } from './Metadata'
import { Backups, Health, ImportTools, Notifications, RemoteAccess } from './Ops'
import { Lists, PortalSettings, RequestSettings, Tasks } from './Phase2'
import { Presets } from './Presets'
import { TraktSettings } from './Trakt'
import { MediaServers, StorageSettings, Trash } from './Storage'
import { UsersSection } from './Users'

export type SettingsSection = { id: string; label: string; blurb: string; icon: LucideIcon; min?: Role; component: ComponentType; group: string }

export const sections: SettingsSection[] = [
  { id: 'account', group: 'You', label: 'Account', blurb: 'Your profile, appearance and sign-in.', icon: UserRound, component: Account },

  { id: 'metadata', group: 'Library', label: 'Metadata', blurb: 'The keys Marrow uses to look up films and series.', icon: Database, min: 'admin', component: Metadata },
  { id: 'storage', group: 'Library', label: 'Storage and folders', blurb: 'Where the library lives and how files are named.', icon: FolderTree, min: 'admin', component: StorageSettings },
  { id: 'presets', group: 'Library', label: 'Quality presets', blurb: 'What counts as good enough, and which release wins.', icon: SlidersHorizontal, min: 'admin', component: Presets },
  { id: 'lists', group: 'Library', label: 'Import lists', blurb: 'Watchlists that add titles on their own, and titles to keep out.', icon: ListPlus, min: 'admin', component: Lists },
  { id: 'requests', group: 'Library', label: 'Requests', blurb: 'How many titles people may ask for.', icon: Inbox, min: 'admin', component: RequestSettings },

  { id: 'media-servers', group: 'Library', label: 'Media servers', blurb: 'Plex, Jellyfin and Emby: rescans and links.', icon: MonitorPlay, min: 'admin', component: MediaServers },
  { id: 'trakt', group: 'Library', label: 'Trakt', blurb: 'Whether people can sync what they have watched.', icon: CircleCheck, min: 'admin', component: TraktSettings },
  { id: 'import', group: 'Library', label: 'Bring a library across', blurb: 'From Radarr, Sonarr or folders already on disk.', icon: Import, min: 'admin', component: ImportTools },
  { id: 'trash', group: 'Library', label: 'Trash', blurb: 'Deleted and replaced files, kept for a while.', icon: Trash2, min: 'editor', component: Trash },

  { id: 'indexers', group: 'Downloads', label: 'Indexers', blurb: 'Where Marrow looks for releases.', icon: Radar, min: 'admin', component: Indexers },
  { id: 'clients', group: 'Downloads', label: 'Download clients', blurb: 'The clients that do the downloading, and what happens when one fails.', icon: HardDriveDownload, min: 'admin', component: DownloadClients },
  { id: 'subtitles', group: 'Downloads', label: 'Subtitles', blurb: 'Languages to fetch and where from.', icon: Captions, min: 'admin', component: SubtitleSettings },

  { id: 'portal', group: 'System', label: 'Home tiles', blurb: 'Shortcuts to your other services, with health badges.', icon: LayoutGrid, min: 'admin', component: PortalSettings },
  { id: 'users', group: 'System', label: 'Users', blurb: 'Who can use Marrow and what they can do.', icon: Users, min: 'admin', component: UsersSection },
  { id: 'authentication', group: 'System', label: 'Authentication', blurb: 'How people sign in.', icon: KeyRound, min: 'admin', component: AuthSettings },
  { id: 'notifications', group: 'System', label: 'Notifications', blurb: 'Messages to your phone or chat when something happens.', icon: BellRing, min: 'admin', component: Notifications },
  { id: 'remote-access', group: 'System', label: 'Remote access', blurb: 'Reach Marrow from outside through a Cloudflare Tunnel.', icon: Globe, min: 'admin', component: RemoteAccess },
  { id: 'backups', group: 'System', label: 'Backups', blurb: 'Scheduled copies of the database, and how to restore one.', icon: ArchiveRestore, min: 'admin', component: Backups },
  { id: 'health', group: 'System', label: 'Health', blurb: 'Checks on everything Marrow depends on.', icon: HeartPulse, min: 'admin', component: Health },
  { id: 'tasks', group: 'System', label: 'Tasks', blurb: 'Background jobs and when they next run.', icon: ListTodo, min: 'admin', component: Tasks },
  { id: 'audit', group: 'System', label: 'Audit log', blurb: 'A record of sign-ins and changes.', icon: ScrollText, min: 'admin', component: Audit },
  { id: 'about', group: 'System', label: 'About', blurb: 'Version and where Marrow is running.', icon: Info, component: About },
]
