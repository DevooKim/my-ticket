import { adesWithoutBot } from './models'
import { runnerADEs } from './runs'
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
