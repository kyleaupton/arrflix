import type { PathCheck, PathCheckLibrary } from '@/client/types.gen'
import { formatBytes } from '@/lib/format'

export type PathCheckTone = 'ok' | 'maybe' | 'problem' | 'muted'

/** A path check as one headline and the sentences of evidence behind it. */
export interface PathCheckSummary {
  tone: PathCheckTone
  headline: string
  details: string[]
}

/**
 * Words for a path check, shared by the downloader dialog and the downloader
 * list's warning, so both say the same thing. `name` is the downloader's
 * display name.
 */
export function pathCheckSummary(check: PathCheck, name: string): PathCheckSummary {
  const found = check.found ?? []
  switch (check.status) {
    case 'confirmed': {
      const first = found[0]
      const count = found.length === 1 ? 'a recent download' : `${found.length} recent downloads`
      return {
        tone: 'ok',
        headline: `Arrflix can see ${name}'s downloads`,
        details: first
          ? [`Found ${count}, e.g. ${first.name}${sizeNote(first.size)} at ${first.arrflixPath}.`]
          : [],
      }
    }
    case 'likely': {
      const f = check.saveFolder
      const details = f
        ? [
            `${name} saves to ${f.downloaderPath}, and Arrflix finds that folder at ${f.arrflixPath}.`,
          ]
        : []
      if (f?.sameDisk && f.downloaderFreeBytes != null) {
        details.push(`Both report ${formatBytes(f.downloaderFreeBytes)} free on that disk.`)
      }
      details.push(
        `${name} has no finished downloads to confirm with yet. Arrflix checks again after the first one.`,
      )
      return { tone: 'maybe', headline: `Arrflix can probably see ${name}'s downloads`, details }
    }
    case 'not_visible':
      return {
        tone: 'problem',
        headline: `Arrflix can't see ${name}'s downloads`,
        details: notVisibleDetails(check, name),
      }
    default:
      return {
        tone: 'muted',
        headline: "Couldn't check paths",
        details: check.message ? [sentence(check.message)] : [],
      }
  }
}

function notVisibleDetails(check: PathCheck, name: string): string[] {
  const m = check.missing
  if (m) {
    if (m.problem === 'size_mismatch') {
      return [
        `${name} has ${m.name} at ${m.downloaderPath}. Arrflix found a file at ${m.arrflixPath}, but it's ${formatBytes(m.arrflixSize)}, not ${formatBytes(m.size)}, so it isn't the same file.`,
      ]
    }
    return [
      `${name} has ${m.name} at ${m.downloaderPath}. Arrflix looked at ${m.arrflixPath} and found nothing.`,
    ]
  }
  const f = check.saveFolder
  if (!f) return []
  if (!f.exists) {
    return [
      `${name} saves to ${f.downloaderPath}. Arrflix looked at ${f.arrflixPath} and found nothing.`,
    ]
  }
  return [
    `${name} saves to ${f.downloaderPath}, and Arrflix has a folder at ${f.arrflixPath}, but it's on a different disk: ${formatBytes(f.downloaderFreeBytes)} free for ${name}, ${formatBytes(f.arrflixFreeBytes)} for Arrflix.`,
  ]
}

/** What importing from the downloader's folder into a library does. */
export function libraryVerdictText(lib: PathCheckLibrary): string {
  switch (lib.verdict) {
    case 'hardlink':
      return 'hardlinks (no extra space)'
    case 'copy':
      return 'different disk, so imports copy (twice the space)'
    default:
      return `couldn't compare with ${lib.rootPath}`
  }
}

function sizeNote(size: number): string {
  return size > 0 ? ` (${formatBytes(size)})` : ''
}

// A check's message is either a clause ("the downloader is disabled") or a
// finished sentence from the downloader client's own login errors.
function sentence(s: string): string {
  return /[.!?]$/.test(s) ? s : capitalize(s) + '.'
}

function capitalize(s: string): string {
  return s.charAt(0).toUpperCase() + s.slice(1)
}
