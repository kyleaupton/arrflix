import { computed } from 'vue'
import { useQuery } from '@tanstack/vue-query'
import {
  downloadJobsListOptions,
  notificationsUnreadCountOptions,
  requestsListOptions,
  unmatchedFilesListOptions,
} from '@/client/@tanstack/vue-query.gen'
import type { DownloadJobWithSummary } from '@/client/types.gen'
import { DOWNLOADS, MATCHING, NOTIFICATIONS, REQUESTS } from '@/lib/navigation'
import { useAuthStore } from '@/stores/auth'

const FAILED = ['download_failed', 'partial_failure', 'import_failed']

// A retry is a new job pointing at the failed one, which then no longer needs anyone.
function failedJobs(jobs: DownloadJobWithSummary[]) {
  const retried = new Set(jobs.map((job) => job.previousJobId))
  return jobs.filter((job) => FAILED.includes(job.importStatus) && !retried.has(job.id)).length
}

/**
 * What is waiting for this user behind each link, by the link's address. The
 * realtime bindings keep all but notifications live. A count that can't be read
 * is 0: it must never take the navigation down with it.
 */
export function useWaitingCounts() {
  const auth = useAuthStore()

  const requests = useQuery(
    computed(() => ({
      ...requestsListOptions({ query: { status: 'pending' } }),
      enabled: auth.canReviewRequests,
    })),
  )
  const jobs = useQuery(
    computed(() => ({ ...downloadJobsListOptions(), enabled: auth.canViewJobs })),
  )
  // The total covers every page, so the smallest page is enough.
  const unmatched = useQuery(
    computed(() => ({
      ...unmatchedFilesListOptions({ query: { page: 1, pageSize: 1 } }),
      enabled: auth.canViewUnmatched,
    })),
  )
  // No event announces a notification, so this one polls.
  const unread = useQuery(
    computed(() => ({
      ...notificationsUnreadCountOptions(),
      enabled: auth.isAuthenticated,
      refetchInterval: 60_000,
    })),
  )

  return computed<Record<string, { count: number; meaning: string }>>(() => ({
    [REQUESTS.to]: {
      count: requests.data.value?.length ?? 0,
      meaning: 'waiting for a decision',
    },
    [DOWNLOADS.to]: { count: failedJobs(jobs.data.value ?? []), meaning: 'failed' },
    [MATCHING.to]: {
      count: unmatched.data.value?.pagination.total ?? 0,
      meaning: 'waiting for a match',
    },
    [NOTIFICATIONS.to]: { count: unread.data.value?.count ?? 0, meaning: 'unread' },
  }))
}
