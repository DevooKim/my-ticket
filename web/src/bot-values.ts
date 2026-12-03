import type { Row } from './store/model'

// What the bot form edits. A blank model or effort means the issue's assigner picks one.
export type BotValues = { name: string; ade: string; model: string; effort: string; role: string; scope: string; instructions: string }

const keys: readonly (keyof BotValues)[] = ['name', 'ade', 'model', 'effort', 'role', 'scope', 'instructions']
const text = (value: unknown) => typeof value === 'string' ? value : ''

export function botValues(bot: Row, name: string): BotValues {
  return {
    name, ade: text(bot.ade), model: text(bot.model), effort: text(bot.effort),
    role: text(bot.role) || 'worker', scope: text(bot.scope) || 'commit', instructions: text(bot.instructions),
  }
}

// The first `<name>-2`, `-3`, ... nobody uses yet, so a copy can be made without renaming first.
export function freeName(name: string, taken: Iterable<string>): string {
  const used = new Set([...taken].map(item => item.toLowerCase()))
  let n = 2
  while (used.has(`${name}-${n}`.toLowerCase())) n++
  return `${name}-${n}`
}

// A copy keeps every setting of the bot it was made from; only the name differs.
export function botCopy(bot: Row, name: string, taken: Iterable<string>): BotValues {
  return botValues(bot, freeName(name, taken))
}

export const trimmed = (values: BotValues): BotValues => ({ ...values, name: values.name.trim(), model: values.model.trim(), effort: values.effort.trim() })

// The fields that differ, in the shape `bot.update` takes. A cleared model or effort goes as null.
export function botPatch(saved: BotValues, next: BotValues): Record<string, string | null> {
  const patch: Record<string, string | null> = {}
  for (const key of keys) {
    if (saved[key] === next[key]) continue
    patch[key] = (key === 'model' || key === 'effort') && next[key] === '' ? null : next[key]
  }
  return patch
}

// A new bot starts on; the switch in the lists is the only place that turns it off.
export function botCreate(id: string, values: BotValues): Row {
  const { name, ade, model, effort, role, scope, instructions } = trimmed(values)
  return { id, name, ade, role, scope, instructions, enabled: true, ...(model && { model }), ...(effort && { effort }) }
}
