import { expect, test } from 'vitest'
import { notificationTarget } from './notificationTarget'

test.each([
  ['request.pending', { tmdbId: 1, type: 'movie' }, '/requests?tab=queue'],
  ['request.approved', { tmdbId: 1, type: 'movie' }, '/requests'],
  ['request.denied', { tmdbId: 1, type: 'series' }, '/requests'],
  ['want.available', { tmdbId: 693134, type: 'movie' }, '/movie/693134'],
  ['want.available', { tmdbId: 1399, type: 'series' }, '/series/1399'],
  ['download.failed', { tmdbId: 1399, type: 'series' }, '/series/1399'],
  ['test', undefined, '/'],
  ['want.available', null, '/'],
  ['want.available', { type: 'movie' }, '/'],
  [undefined, undefined, '/'],
] as const)('%s with %o opens %s', (event, media, want) => {
  expect(notificationTarget(event, media)).toBe(want)
})
