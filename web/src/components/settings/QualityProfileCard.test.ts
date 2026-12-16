import { expect, test } from 'vitest'
import { screen } from '@testing-library/vue'
import userEvent from '@testing-library/user-event'
import {
  handleQualityGetProfile,
  handleQualityListBins,
  handleQualityListCustomFormats,
  handleQualityListSizeDefaults,
  handleQualityTestProfile,
} from '@/client/msw.gen'
import type { QualityProfile, QualityTestResult } from '@/client/types.gen'
import { server } from '@/test/server'
import { renderWithApp } from '@/test/render'
import QualityProfileCard from './QualityProfileCard.vue'

const bluray1080 = { Source: 'BluRay', Resolution: '1080p', Modifier: '' }

const profile: QualityProfile = {
  id: '00000000-0000-0000-0000-000000000001',
  name: 'HD',
  domain: 'movie',
  bins: [bluray1080],
  cutoff: bluray1080,
  minSeeders: 5,
  indexers: [],
  gates: [],
  sizeOverrides: [],
  createdAt: '2026-01-01T00:00:00Z',
  updatedAt: '2026-01-01T00:00:00Z',
}

function testResult(overrides: Partial<QualityTestResult> = {}): QualityTestResult {
  return {
    Bin: bluray1080,
    Disposition: 'grabbed',
    Passed: true,
    RejectReason: { Gate: '', Detail: '' },
    Score: 0,
    Subject: {} as QualityTestResult['Subject'],
    Trace: [],
    missing: [],
    ...overrides,
  }
}

function cardReads() {
  return [
    handleQualityGetProfile({ body: { ...profile, formats: [] } }),
    handleQualityListBins({ body: [{ bin: bluray1080, name: 'Bluray-1080p' }] }),
    handleQualityListSizeDefaults({ body: [] }),
    handleQualityListCustomFormats({ body: [] }),
  ]
}

async function runTest(title: string) {
  renderWithApp(QualityProfileCard, { props: { profile, fields: [] } })
  await userEvent.click(screen.getByText('HD'))
  await userEvent.type(
    await screen.findByPlaceholderText('e.g. Dune.2021.2160p.BluRay.REMUX-FraMeSToR'),
    title,
  )
  await userEvent.click(screen.getByRole('button', { name: 'Test' }))
}

test("REQ-MCP-004: the profile test names the inputs it wasn't given", async () => {
  server.use(
    ...cardReads(),
    handleQualityTestProfile({
      body: testResult({
        missing: [
          { path: 'candidate.seeders', label: 'Seeders' },
          { path: 'candidate.size', label: 'Size' },
        ],
      }),
    }),
  )

  await runTest('Dune.2021.1080p.BluRay.x264-GRP')

  expect(
    await screen.findByText("Not checked, because it wasn't given: Seeders, Size"),
  ).toBeInTheDocument()
})

test('REQ-MCP-004: the profile test shows no missing line when nothing was missing', async () => {
  server.use(...cardReads(), handleQualityTestProfile({ body: testResult() }))

  await runTest('Dune.2021.1080p.BluRay.x264-GRP')

  expect(await screen.findByText('Passed')).toBeInTheDocument()
  expect(screen.queryByText(/Not checked, because/)).not.toBeInTheDocument()
})
