import { beforeAll, beforeEach, expect, test, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { QueryClient } from '@tanstack/vue-query'
import {
  downloadJobsListQueryKey,
  titleStatusGetQueryKey,
  trackingByTmdbQueryKey,
} from '@/client/@tanstack/vue-query.gen'
import { installRealtime } from '@/realtime/bindings'
import { isConnected } from '@/realtime/connection'
import { readTitleProgress } from '@/realtime/titleProgress'
import { openEventStream } from '@/test/realtime'

const qc = new QueryClient()
beforeAll(() => installRealtime(qc))
beforeEach(() => {
  setActivePinia(createPinia())
  qc.clear()
})

async function connected() {
  const stream = openEventStream()
  await expect.poll(() => isConnected.value).toBe(true)
  return stream
}

test('a download update replaces its job in the cached list, or adds it', async () => {
  const stream = await connected()
  const key = downloadJobsListQueryKey()
  qc.setQueryData(key, [{ id: 'a', progress: 0.1 }] as never)

  stream.send('download_job_updated', { id: 'a', progress: 0.5 })
  stream.send('download_job_updated', { id: 'b', progress: 0 })

  await expect
    .poll(() => qc.getQueryData(key))
    .toEqual([
      { id: 'a', progress: 0.5 },
      { id: 'b', progress: 0 },
    ])
})

test('a title change marks only that title stale', async () => {
  const stream = await connected()
  const key = (tmdbId: number) => titleStatusGetQueryKey({ path: { mediaType: 'movie', tmdbId } })
  qc.setQueryData(key(1), {} as never)
  qc.setQueryData(key(2), {} as never)

  stream.send('title_status', { mediaType: 'movie', tmdbId: 1 })

  await expect.poll(() => qc.getQueryState(key(1))?.isInvalidated).toBe(true)
  expect(qc.getQueryState(key(2))?.isInvalidated).toBe(false)
})

test('a want update lands only in the tracking it belongs to', async () => {
  const stream = await connected()
  const key = (tmdbId: number) => trackingByTmdbQueryKey({ path: { tmdbId } })
  const entry = (id: string) =>
    ({ tracking: { id }, wants: [{ id: 'w', trackingId: id, status: 'searching' }] }) as never
  qc.setQueryData(key(1), entry('t1'))
  qc.setQueryData(key(2), entry('t2'))

  stream.send('want_updated', { id: 'w', trackingId: 't1', status: 'grabbed' })

  await expect.poll(() => qc.getQueryData(key(1))).toMatchObject({ wants: [{ status: 'grabbed' }] })
  expect(qc.getQueryData(key(2))).toMatchObject({ wants: [{ status: 'searching' }] })
})

test('download progress is kept per title, outside the query cache', async () => {
  const stream = await connected()
  stream.send('title_progress', { mediaType: 'movie', tmdbId: 1, progress: 0.4 })

  await expect.poll(() => readTitleProgress('movie', 1)?.progress).toBe(0.4)
  expect(qc.getQueryCache().getAll()).toHaveLength(0)

  vi.setSystemTime(Date.now() + 61_000)
  expect(readTitleProgress('movie', 1)).toBeNull()
  vi.useRealTimers()
})

test('reconnecting after a drop marks everything stale', async () => {
  const stream = await connected()
  const key = downloadJobsListQueryKey()
  qc.setQueryData(key, [])

  stream.drop()

  await expect.poll(() => qc.getQueryState(key)?.isInvalidated, { timeout: 3000 }).toBe(true)
})
