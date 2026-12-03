import { useEffect, useSyncExternalStore } from 'react'

// One version for the server, mt, the web and the Mac app (SPEC §19). A build that is not the release
// commit reads 0.1.0+abc1234; the part before "+" is the release number.
export const appVersion: string = __APP_VERSION__
export const changelogSource: string = __CHANGELOG__

export const releaseNumber = (version: string) => version.split('+')[0] ?? ''

// A runner older or newer than its server drifts apart silently (new features stop working), so any
// difference counts. A runner that has not reported a version, or a server not yet asked, says nothing.
export function runnerOutdated(runnerVersion: unknown, serverVersion: string | undefined): boolean {
  return typeof runnerVersion === 'string' && runnerVersion !== '' && serverVersion !== undefined && runnerVersion !== serverVersion
}

function numbers(version: string): number[] | undefined {
  const match = /^(\d+)\.(\d+)\.(\d+)$/.exec(releaseNumber(version))
  return match ? [Number(match[1]), Number(match[2]), Number(match[3])] : undefined
}

// True when `version` is a later release than `than`. Anything that is not x.y.z is never newer.
export function isNewerRelease(version: string, than: string): boolean {
  const a = numbers(version)
  const b = numbers(than)
  if (!a || !b) return false
  for (let i = 0; i < 3; i++) {
    const x = a[i] ?? 0
    const y = b[i] ?? 0
    if (x !== y) return x > y
  }
  return false
}

export type Release = { version: string; date?: string; body: string }

// The "## x.y.z (date)" sections of CHANGELOG.md, newest first as the file has them. "## 다음 버전"
// (not released yet) is not a release and is left out.
export function parseChangelog(source: string): Release[] {
  const releases: Release[] = []
  let current: { version: string; date?: string; lines: string[] } | undefined
  const close = () => { if (current) releases.push({ version: current.version, date: current.date, body: current.lines.join('\n').trim() }) }
  for (const line of source.split('\n')) {
    if (/^## /.test(line)) {
      close()
      const match = /^## (\d+\.\d+\.\d+)(?:\s+\((\d{4}-\d{2}-\d{2})\))?\s*$/.exec(line)
      current = match?.[1] ? { version: match[1], date: match[2], lines: [] } : undefined
    } else if (current) {
      current.lines.push(line)
    }
  }
  close()
  return releases
}

export const releases: readonly Release[] = parseChangelog(changelogSource)

// Which release to announce after an update. A device that never ran this web app (nothing stored) is
// not "updated": it remembers the version quietly. Only a newer release with notes is announced.
export function releaseToAnnounce(stored: string | null, current: string, list: readonly Release[]): string | undefined {
  if (stored === null) return undefined
  const number = releaseNumber(current)
  if (!isNewerRelease(number, stored)) return undefined
  return list.some(release => release.version === number) ? number : undefined
}

const seenKey = 'mt.seenVersion'

// A stored value that is not x.y.z counts as nothing stored.
function readSeen(): string | null {
  try {
    const value = localStorage.getItem(seenKey)
    return value !== null && numbers(value) !== undefined ? value : null
  } catch {
    return null
  }
}

function writeSeen(version: string) {
  try { localStorage.setItem(seenKey, version) } catch { /* storage can be blocked; the notice may then come back once */ }
}

// Decided once when the page loads and remembered right away, so a release is announced one time per device.
export const announced: string | undefined = (() => {
  const stored = readSeen()
  // Never write an older number over a newer one: after a rollback and a new deploy the notes would come twice.
  if (stored === null || isNewerRelease(appVersion, stored)) writeSeen(releaseNumber(appVersion))
  return releaseToAnnounce(stored, appVersion, releases)
})()

export type VersionNotice = { kind: 'update'; from: string; to?: string } | { kind: 'released'; version: string }

// One notice at a time, and a pending update comes first: a page that is out of date should not be
// celebrating its own release notes.
export function versionNotice(input: { updateReady: boolean; serverVersion?: string; app: string; announce?: string }): VersionNotice | undefined {
  const stale = input.serverVersion !== undefined && input.serverVersion !== input.app
  if (input.updateReady || stale) return { kind: 'update', from: input.app, to: stale ? input.serverVersion : undefined }
  return input.announce === undefined ? undefined : { kind: 'released', version: input.announce }
}

// The server's own version, read from /api/health (open to anyone, so it works before login too).
export async function fetchServerVersion(fetcher: typeof fetch = fetch): Promise<string | undefined> {
  try {
    const response = await fetcher('/api/health', { cache: 'no-store' })
    if (!response.ok) return undefined
    const body: unknown = await response.json()
    if (typeof body !== 'object' || body === null || !('version' in body) || typeof body.version !== 'string' || body.version === '') return undefined
    const commit = 'commit' in body && typeof body.commit === 'string' ? body.commit : ''
    return commit ? `${body.version}+${commit}` : body.version
  } catch {
    return undefined
  }
}

const listeners = new Set<() => void>()
let serverVersion: string | undefined
let reading: Promise<void> | undefined

// Asks the server again. Called on start, on every reconnect (a deploy restarts the server) and when the app comes back to the front.
export function refreshServerVersion(): Promise<void> {
  reading ??= fetchServerVersion().then(version => {
    if (version !== undefined && version !== serverVersion) {
      serverVersion = version
      for (const listener of listeners) listener()
    }
  }).finally(() => { reading = undefined })
  return reading
}

export function useServerVersion(): string | undefined {
  return useSyncExternalStore(
    listener => { listeners.add(listener); return () => { listeners.delete(listener) } },
    () => serverVersion,
    () => undefined,
  )
}

// Keeps useServerVersion fresh while mounted. `online` is the sync socket's state: each time it comes back, the server may be new.
export function useServerVersionWatch(online: boolean) {
  useEffect(() => {
    if (online) void refreshServerVersion()
  }, [online])
  useEffect(() => {
    const visible = () => { if (document.visibilityState === 'visible') void refreshServerVersion() }
    document.addEventListener('visibilitychange', visible)
    return () => document.removeEventListener('visibilitychange', visible)
  }, [])
}
