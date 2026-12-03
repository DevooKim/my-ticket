import { runnerConnected } from './runs'
import type { Row } from './store/model'

// What a runner found on its machine (SPEC §6.1 runners.models): per ADE, the models it can run and the
// efforts it takes. An empty efforts list means the ADE has no effort of its own; `error` means detection failed.
export type ModelInfo = { id: string; label?: string; efforts?: string[] }
export type Catalog = { ade: string; models: ModelInfo[]; efforts: string[]; error?: string }

const strings = (value: unknown): string[] => Array.isArray(value) ? value.filter((item): item is string => typeof item === 'string' && item !== '') : []

function readModel(value: unknown): ModelInfo | undefined {
  if (typeof value !== 'object' || value === null) return undefined
  const { id, label, efforts } = value as Record<string, unknown>
  if (typeof id !== 'string' || id === '') return undefined
  const list = strings(efforts)
  return { id, ...(typeof label === 'string' && label !== '' && { label }), ...(list.length > 0 && { efforts: list }) }
}

// `models` is a JSON array stored as text; a runner that never reported has '[]' or nothing.
export function runnerCatalogs(runner: Row): Catalog[] {
  let value: unknown
  try {
    value = JSON.parse(String(runner.models || '[]'))
  } catch {
    return []
  }
  if (!Array.isArray(value)) return []
  const catalogs: Catalog[] = []
  for (const item of value) {
    if (typeof item !== 'object' || item === null) continue
    const { ade, models, efforts, error } = item as Record<string, unknown>
    if (typeof ade !== 'string') continue
    catalogs.push({
      ade,
      models: Array.isArray(models) ? models.flatMap(model => readModel(model) ?? []) : [],
      efforts: strings(efforts),
      ...(typeof error === 'string' && error !== '' && { error }),
    })
  }
  return catalogs
}

export type ModelChoice = ModelInfo & { runners: string[] }
export type DetectionSource = { id: string; name: string; at?: number; connected: boolean; error?: string }

export type ADEChoices = {
  // Whether any runner has reported on this ADE, failed or not; without it the fields stay plain text.
  reported: boolean
  models: ModelChoice[]
  efforts: string[]
  sources: DetectionSource[]
}

// The runners' lists for one ADE merged into one; each model remembers which runners have it.
export function adeChoices(runners: readonly Row[], ade: string, now: number): ADEChoices {
  const out: ADEChoices = { reported: false, models: [], efforts: [], sources: [] }
  for (const runner of runners) {
    const catalog = runnerCatalogs(runner).find(item => item.ade === ade)
    if (!catalog) continue
    out.reported = true
    const name = String(runner.name ?? '')
    const at = typeof runner.models_at === 'string' ? Date.parse(runner.models_at) : Number.NaN
    out.sources.push({ id: String(runner.id), name, ...(!Number.isNaN(at) && { at }), connected: runnerConnected(runner, now), ...(catalog.error && { error: catalog.error }) })
    for (const model of catalog.models) {
      const have = out.models.find(item => item.id === model.id)
      if (have) have.runners.push(name)
      else out.models.push({ ...model, runners: [name] })
    }
    for (const effort of catalog.efforts) if (!out.efforts.includes(effort)) out.efforts.push(effort)
  }
  return out
}

// The efforts a model takes: its own list when the ADE gave one (codex), else the ADE's.
export function effortsFor(choices: ADEChoices, model: string): string[] {
  return choices.models.find(item => item.id === model)?.efforts ?? choices.efforts
}

export const inList = (choices: ADEChoices, model: string) => choices.models.some(item => item.id === model)

// ADEs a runner found that no bot uses yet, in the order they were reported.
export function adesWithoutBot(bots: readonly Row[], ades: readonly string[]): string[] {
  const used = new Set(bots.map(bot => String(bot.ade)))
  return ades.filter(ade => !used.has(ade))
}
