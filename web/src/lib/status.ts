// What a title's state means to the person looking at it. The stored status
// only says what is on disk and what has been released: a film with no file is
// stored as "wanted" even when Marrow was told to leave it alone.

import type { ItemStatus } from './types'

export type ShownStatus = ItemStatus | 'unmonitored'

/**
 * Wanted and Partial mean Marrow is still after something, so only a monitored
 * title can be either. Unmonitored, with nothing here it is just that; with
 * some of it here, what is here is all that is wanted, so it is Available (as a
 * series already is when its missing episodes are not monitored). A download
 * in progress is a download either way.
 */
export function shownStatus({ status, monitored }: { status: ItemStatus; monitored: boolean }): ShownStatus {
  if (monitored) return status
  return status === 'wanted' ? 'unmonitored' : status === 'partial' ? 'available' : status
}
