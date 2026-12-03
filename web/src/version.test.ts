import { expect, test } from 'vitest'
import { fetchServerVersion, isNewerRelease, parseChangelog, releaseNumber, releaseToAnnounce, runnerOutdated, versionNotice } from './version'
import { runnerLine } from './settings-steps'

const changelog = `# 변경 내용

## 다음 버전

### 추가

- 아직 안 나온 것

## 2.1.0 (2026-03-04)

### 추가

- 새 기능

## 2.0.0

- 첫 기능
`

test('the changelog is read into releases, and the section for the next version is not one', () => {
  expect(parseChangelog(changelog)).toEqual([
    { version: '2.1.0', date: '2026-03-04', body: '### 추가\n\n- 새 기능' },
    { version: '2.0.0', date: undefined, body: '- 첫 기능' },
  ])
  expect(parseChangelog('')).toEqual([])
})

test('the repository changelog has at least one release', () => {
  // Whatever VERSION is today, this file must stay readable by the web build.
  expect(parseChangelog(__CHANGELOG__).length).toBeGreaterThan(0)
})

test('the build version is a release number, with the commit after + when it is not a release commit', () => {
  expect(__APP_VERSION__).toMatch(/^\d+\.\d+\.\d+(\+[0-9a-f]+)?$/)
  expect(releaseNumber('1.2.3+abc1234')).toBe('1.2.3')
  expect(releaseNumber('1.2.3')).toBe('1.2.3')
})

test.each([
  ['1.2.4', '1.2.3', true],
  ['1.10.0', '1.9.9', true],
  ['2.0.0+abc', '1.9.9', true],
  ['1.2.3+abc', '1.2.3', false],
  ['1.2.3', '1.2.4', false],
  ['dev', '1.2.3', false],
])('%s is newer than %s: %s', (version, than, newer) => {
  expect(isNewerRelease(version, than)).toBe(newer)
})

test.each([
  ['1.2.3', '1.2.3', false],
  ['1.2.3', '1.2.3+abc1234', true],
  ['1.2.3+abc1234', '1.2.3+def5678', true],
  ['1.2.3+abc1234', '1.2.3+abc1234', false],
  ['1.2.2', '1.2.3', true],
  ['', '1.2.3', false],
  [undefined, '1.2.3', false],
  ['1.2.3', undefined, false],
])('a runner on %j against a server on %j is outdated: %s', (runner, server, outdated) => {
  expect(runnerOutdated(runner, server)).toBe(outdated)
})

const connected = { tool: 'herdr', ades: '["claude"]', last_seen_at: '2026-12-03T09:59:50Z' }
const now = Date.parse('2026-12-03T10:00:00Z')

test('a runner line shows the runner version and says when it differs from the server', () => {
  expect(runnerLine({ ...connected, version: '1.2.3' }, now, '1.2.3')).toBe('연결됨 · Herdr · 1.2.3 · ADE 1개')
  expect(runnerLine({ ...connected, version: '1.2.2' }, now, '1.2.3')).toBe('연결됨 · Herdr · 1.2.2 · 업데이트 필요 · ADE 1개')
  expect(runnerLine({ ...connected, version: '1.2.2' }, now)).toBe('연결됨 · Herdr · 1.2.2 · ADE 1개')
  expect(runnerLine({ ...connected, version: '' }, now, '1.2.3')).toBe('연결됨 · Herdr · ADE 1개')
  expect(runnerLine({ name: 'new', version: '', last_seen_at: null }, now, '1.2.3')).toBe('연결 대기')
})

test('a release is announced once, only after an update to a release that has notes', () => {
  const list = parseChangelog(changelog)
  expect(releaseToAnnounce(null, '2.1.0', list)).toBeUndefined()
  expect(releaseToAnnounce('2.0.0', '2.1.0', list)).toBe('2.1.0')
  expect(releaseToAnnounce('2.0.0', '2.1.0+abc1234', list)).toBe('2.1.0')
  expect(releaseToAnnounce('2.1.0', '2.1.0+abc1234', list)).toBeUndefined()
  expect(releaseToAnnounce('2.1.0', '2.0.0', list)).toBeUndefined()
  expect(releaseToAnnounce('2.0.0', '2.0.1', list)).toBeUndefined()
})

test('one notice at a time, and a pending update comes first', () => {
  const app = '1.0.0'
  expect(versionNotice({ updateReady: false, app })).toBeUndefined()
  expect(versionNotice({ updateReady: false, app, serverVersion: app })).toBeUndefined()
  expect(versionNotice({ updateReady: false, app, announce: '1.0.0' })).toEqual({ kind: 'released', version: '1.0.0' })
  expect(versionNotice({ updateReady: true, app, serverVersion: app })).toEqual({ kind: 'update', from: app, to: undefined })
  expect(versionNotice({ updateReady: true, app, serverVersion: '1.1.0' })).toEqual({ kind: 'update', from: app, to: '1.1.0' })
  // The server is on another version while no new shell has arrived yet: the same prompt, not a second one.
  expect(versionNotice({ updateReady: false, app, serverVersion: '1.1.0+abc1234', announce: '1.0.0' })).toEqual({ kind: 'update', from: app, to: '1.1.0+abc1234' })
})

test('the server version is read from the health answer', async () => {
  const answer = (body: unknown, ok = true) => (() => Promise.resolve({ ok, json: () => Promise.resolve(body) })) as unknown as typeof fetch
  expect(await fetchServerVersion(answer({ status: 'ok', version: '1.2.3', commit: 'abc1234' }))).toBe('1.2.3+abc1234')
  expect(await fetchServerVersion(answer({ status: 'ok', version: '1.2.3' }))).toBe('1.2.3')
  expect(await fetchServerVersion(answer({ status: 'ok' }))).toBeUndefined()
  expect(await fetchServerVersion(answer({}, false))).toBeUndefined()
  expect(await fetchServerVersion((() => Promise.reject(new Error('offline'))) as typeof fetch)).toBeUndefined()
})
