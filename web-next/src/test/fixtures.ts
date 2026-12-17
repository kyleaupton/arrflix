// Builders for API payloads. Each returns a complete, spec-typed value with
// neutral defaults, so a test states only the fields its scenario turns on.

import { HttpResponse } from 'msw'
import type {
  BootstrapResponse,
  InboxPage,
  MeResponse,
  ProblemDetails,
  Request,
} from '@/client/types.gen'

export function me(overrides: Partial<MeResponse> = {}): MeResponse {
  return {
    sub: '00000000-0000-0000-0000-000000000001',
    name: 'member',
    email: 'member@example.com',
    roles: ['requester'],
    perspective: 'requester',
    permissions: ['library.read', 'requests.view.own'],
    ...overrides,
  }
}

export function bootstrap(overrides: Partial<BootstrapResponse> = {}): BootstrapResponse {
  return {
    initialized: true,
    config: { siteTitle: 'Arrflix', signupStrategy: 'invite_only', version: 'test' },
    user: { id: me().sub, email: 'member@example.com', username: 'member' },
    ...overrides,
  }
}

/** A page of the unmatched list when `total` files are waiting. */
export function unmatchedFiles(total: number): InboxPage {
  return {
    countsByOutcome: {},
    data: [],
    pagination: { page: 1, pageSize: 1, total, totalPages: total },
  }
}

export function request(overrides: Partial<Request> = {}): Request {
  return {
    id: '00000000-0000-0000-0000-0000000000a1',
    requestedBy: me().sub,
    type: 'movie',
    tmdbId: 603,
    tier: 'HD',
    status: 'pending',
    scopeRule: 'all',
    spawnedTrackingId: '',
    decidedBy: '',
    decidedAt: null,
    decisionAuto: null,
    deniedReason: null,
    createdAt: '2026-01-01T00:00:00Z',
    updatedAt: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

/** An RFC 9457 error response, for a resolver to return. */
export function problem(status: number, title: string, detail?: string) {
  const body: ProblemDetails = { type: 'about:blank', status, title, detail }
  return HttpResponse.json(body, { status })
}

/**
 * A resolver answering 404, for reads a test needs to settle but doesn't care
 * about (e.g. `handleMediaGetMovie(notFound)`).
 */
export function notFound() {
  return problem(404, 'Not Found')
}
