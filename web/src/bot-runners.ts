import { adesWithoutBot } from './models'
import { runnerADEs, runnerState, runnerStateText, type RunnerState } from './runs'
import type { Row } from './store/model'

// A bot runs on one runner (SPEC §3). These helpers place bots by their runner for the lists and pickers.

// Runners in the order they were registered; their IDs are UUIDv7 made by the server.
export const byRegistration = (runners: readonly Row[]): Row[] => [...runners].sort((a, b) => String(a.id).localeCompare(String(b.id)))

export const isBotOn = (bot: Row, runner: Row) => bot.runner_id === runner.id

export type BotGroup = { runner?: Row; bots: Row[] }

// Every runner with its bots, in registration order. Bots without a runner (a new install before its first runner) come last.
export function botGroups(bots: readonly Row[], runners: readonly Row[]): BotGroup[] {
  const ordered = byRegistration(runners)
  const groups: BotGroup[] = ordered.map(runner => ({ runner, bots: bots.filter(bot => isBotOn(bot, runner)) }))
  const unplaced = bots.filter(bot => !ordered.some(runner => isBotOn(bot, runner)))
  if (unplaced.length) groups.push({ bots: unplaced })
  return groups
}

// The runner name to show next to a bot, only when there is more than one runner to tell apart.
export function botPlaces(bots: readonly Row[], runners: readonly Row[]): ReadonlyMap<string, string> {
  if (runners.length < 2) return new Map()
  const names = new Map(runners.map(runner => [String(runner.id), String(runner.name ?? '')]))
  return new Map(bots.flatMap(bot => {
    const name = names.get(String(bot.runner_id))
    return name ? [[String(bot.actor_id), name] as const] : []
  }))
}

// The runners whose lists a bot's fields read: its own runner, or every runner while it has none.
export function runnersFor(runners: readonly Row[], runnerId: unknown): readonly Row[] {
  return typeof runnerId === 'string' && runnerId ? runners.filter(runner => runner.id === runnerId) : runners
}

// ADEs a runner found that none of its bots use.
export const missingADEs = (bots: readonly Row[], runner: Row) => adesWithoutBot(bots.filter(bot => isBotOn(bot, runner)), runnerADEs(runner))

// Runners show as one line each up to this many; more are summed up in one line so the sidebar does not grow with them.
export const runnerLinesMax = 3
const stateRank: Readonly<Record<RunnerState, number>> = { connected: 0, waiting: 1, disconnected: 2 }

export type RunnerGroup = { state: RunnerState; name: string; text: string; detail?: string }

// One runner as it is: its name and state. Several as a count, saying the worst state among them
// so a runner that dropped out is never hidden behind the ones that are still connected (SPEC §10.6).
export function runnerGroup(runners: readonly Row[], now: number): RunnerGroup | undefined {
  const states = byRegistration(runners).map(runner => [runner, runnerState(runner, now)] as const)
  const [first] = states
  if (!first) return undefined
  if (states.length === 1) return { state: first[1], name: String(first[0].name), text: runnerStateText[first[1]] }
  const worst = states.reduce((a, [, state]) => stateRank[state] > stateRank[a] ? state : a, first[1])
  return {
    state: worst,
    name: `러너 ${states.length}개`,
    text: worst === 'connected' ? runnerStateText.connected : `${runnerStateText[worst]} ${states.filter(([, state]) => state === worst).length}개`,
    detail: states.map(([runner, state]) => `${String(runner.name)} ${runnerStateText[state]}`).join('\n'),
  }
}

export type RunnerLine = RunnerGroup & { key: string; tool?: string }

// The lines under the sidebar: every runner while there are few, otherwise the summary.
export function runnerLines(runners: readonly Row[], now: number): RunnerLine[] {
  const ordered = byRegistration(runners)
  if (ordered.length > runnerLinesMax) {
    const group = runnerGroup(ordered, now)
    return group ? [{ ...group, key: 'all' }] : []
  }
  return ordered.flatMap(runner => {
    const group = runnerGroup([runner], now)
    return group ? [{ ...group, key: String(runner.id), tool: ordered.length === 1 && runner.tool ? String(runner.tool) : undefined }] : []
  })
}
