import { Fragment, useLayoutEffect, useRef } from 'react'
import { NavLink, useParams } from 'react-router'

import { useMe } from '@/lib/session'
import { Empty, PageHeader, cx } from '@/ui/kit'

import { sections } from './sections'

export function SettingsPage() {
  const { section = 'account' } = useParams()
  const { can } = useMe()
  const visible = sections.filter((s) => !s.min || can(s.min))
  const current = visible.find((s) => s.id === section)
  const groups = [...new Set(visible.map((s) => s.group))]
  // The list scrolls on its own: keep the open section's link in sight.
  const navRef = useRef<HTMLElement>(null)
  const reveal = () => {
    const nav = navRef.current
    const link = nav?.querySelector<HTMLElement>('[aria-current="page"]')
    if (!nav || !link) return
    const n = nav.getBoundingClientRect()
    const l = link.getBoundingClientRect()
    if (l.top < n.top) nav.scrollTop -= n.top - l.top + 8
    else if (l.bottom > n.bottom) nav.scrollTop += l.bottom - n.bottom + 8
    if (l.left < n.left) nav.scrollLeft -= n.left - l.left + 8
    else if (l.right > n.right) nav.scrollLeft += l.right - n.right + 8
  }
  useLayoutEffect(reveal, [section])
  // The list is as tall as the room under it. That room grows as the page title scrolls
  // away, so it is measured, not assumed: a fixed allowance left a gap under the list.
  useLayoutEffect(() => {
    const nav = navRef.current
    const page = nav?.closest('main')
    if (!nav || !page) return
    let last = -1
    const measure = () => {
      const top = Math.max(0, Math.round(nav.getBoundingClientRect().top))
      if (top === last) return
      nav.style.setProperty('--nav-top', `${top}px`)
      // A shorter list (the page went back to its top) can cut the open section's link off.
      if (top > last) reveal()
      last = top
    }
    measure()
    page.addEventListener('scroll', measure, { passive: true })
    window.addEventListener('resize', measure)
    return () => {
      page.removeEventListener('scroll', measure)
      window.removeEventListener('resize', measure)
    }
  }, [])
  return (
    <>
      <PageHeader title={current ? current.label : 'Settings'} subtitle={current?.blurb} tab={current ? `${current.label} - Settings` : 'Settings'} />
      <div className="flex flex-col gap-6 lg:flex-row">
        <nav ref={navRef} aria-label="Settings sections" className="flex shrink-0 gap-1 overflow-x-auto pb-1 lg:sticky lg:top-0 lg:max-h-[calc(100dvh-var(--nav-top,7rem)-2rem)] lg:w-52 lg:flex-col lg:self-start lg:overflow-y-auto lg:pb-0">
          {groups.map((g, i) => (
            <Fragment key={g}>
              {groups.length > 1 && <p className={cx('hidden px-3 pb-1 text-[11px] font-semibold tracking-[0.08em] text-muted uppercase lg:block', i > 0 && 'lg:pt-4')}>{g}</p>}
              {visible
                .filter((s) => s.group === g)
                .map((s) => (
                  <NavLink
                    key={s.id}
                    to={`/settings/${s.id}`}
                    className={() => cx('flex h-9 shrink-0 items-center gap-2.5 rounded-xl px-3 text-[13.5px] font-medium whitespace-nowrap transition-colors', s.id === section ? 'bg-accent/14 text-accent' : 'text-ink/80 hover:bg-ink/6')}
                  >
                    <s.icon className="size-4" />
                    {s.label}
                  </NavLink>
                ))}
            </Fragment>
          ))}
        </nav>
        <div className="min-w-0 flex-1">{current ? <current.component /> : <Empty title="No such section" />}</div>
      </div>
    </>
  )
}
