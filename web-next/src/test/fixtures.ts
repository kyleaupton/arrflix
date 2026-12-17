// Builders for API payloads. Each returns a complete, spec-typed value with
// neutral defaults, so a test states only the fields its scenario turns on.

import { HttpResponse } from 'msw'
import type { BootstrapResponse, MeResponse, ProblemDetails } from '@/client/types.gen'

export function me(overrides: Partial<MeResponse> = {}): MeResponse {
  return {
    sub: '00000000-0000-0000-0000-000000000001',
    name: 'member',
    email: 'member@example.com',
    roles: ['requester'],
    perspective: 'requester',
    permissions: ['requests.view.own'],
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
