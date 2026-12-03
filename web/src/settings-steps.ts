import { runnerCatalogs } from './models'
import type { PushState } from './push'
import { adeName, formatDuration, runnerADEs, runnerState, runnerStateText } from './runs'
import { live, type Row } from './store/model'
import { runnerOutdated } from './version'

export const updateNeeded = '업데이트 필요'

export type SetupStep = { id: 'runner' | 'project' | 'repo' | 'push'; label: string; done: boolean; projectId?: string }

// The first-use list on the settings screen: runner → project → repository → notifications (MY-66).
// A device that can never turn notifications on (no support, or the server has no keys) drops that step,
// so the list can still finish and disappear there.
export function setupSteps(runners: readonly Row[], projects: readonly Row[], repos: readonly Row[], push: PushState): SetupStep[] {
  const active = projects.filter(project => live(project) && project.archived_at == null)
  const linked = new Set(repos.filter(repo => live(repo) && typeof repo.path === 'string' && repo.path !== '').map(repo => String(repo.project_id)))
  const unlinked = active.find(project => !linked.has(String(project.id)))
  const steps: SetupStep[] = [
    { id: 'runner', label: '러너 연결', done: runners.some(runner => live(runner) && typeof runner.last_seen_at === 'string' && runner.last_seen_at !== '') },
    { id: 'project', label: '프로젝트 만들기', done: active.length > 0 },
    { id: 'repo', label: '저장소 연결', done: active.some(project => linked.has(String(project.id))), projectId: unlinked ? String(unlinked.id) : undefined },
  ]
  // Until this device's push state is known the step waits, so it never shows as undone on a device that cannot do it.
  if (push.kind === 'ready' || push.kind === 'denied') steps.push({ id: 'push', label: '알림 켜기', done: push.kind === 'ready' && push.on })
  return steps
}

export const setupVisible = (steps: readonly SetupStep[]) => steps.some(step => !step.done)

// One line under a runner's name: its state, then what it reported (tool, version, ADEs, models), or when it was last seen.
// A runner on another version than the server is told to update, since the two drift apart without a sign (SPEC §19).
export function runnerLine(runner: Row, now: number, serverVersion?: string): string {
  const state = runnerState(runner, now)
  if (state === 'waiting') return runnerStateText.waiting
  const ades = runnerADEs(runner)
  const catalogs = runnerCatalogs(runner)
  const models = catalogs.reduce((sum, catalog) => sum + catalog.models.length, 0)
  const lastSeen = Date.parse(String(runner.last_seen_at))
  return [
    runnerStateText[state],
    state === 'disconnected' && !Number.isNaN(lastSeen) ? `마지막 연결 ${formatDuration(now - lastSeen)} 전` : '',
    runner.tool ? (String(runner.tool) === 'herdr' ? 'Herdr' : String(runner.tool)) : '',
    typeof runner.version === 'string' ? runner.version : '',
    runnerOutdated(runner.version, serverVersion) ? updateNeeded : '',
    ades.length ? `ADE ${ades.length}개` : '',
    catalogs.length ? `모델 ${models}개` : '',
    ...catalogs.filter(catalog => catalog.error).map(catalog => `${adeName(catalog.ade)} 감지 실패`),
  ].filter(Boolean).join(' · ')
}
