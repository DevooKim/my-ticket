import { useState, type ReactNode } from 'react'
import { ChoiceField, showsEffort, useADEChoices } from './model-fields'
import { botBlank } from './runs'
import type { Row } from './store/model'

// Model and effort for an issue whose bot leaves them open. Both come from what the bot's runner detected on
// its ADE; empty means the ADE's default. `wrap` lets the caller place each field in its own row.
export function AssignFields({ bot, model, effort, onModel, onEffort, onBlur, pickerClass, wrap = (_, node) => node }: {
  bot: Row; model: string; effort: string; onModel: (value: string, picked: boolean) => void; onEffort: (value: string, picked: boolean) => void; onBlur?: () => void
  pickerClass?: string
  wrap?: (label: string, node: ReactNode) => ReactNode
}) {
  const ade = String(bot.ade)
  const choices = useADEChoices(ade, bot.runner_id)
  return <>
    {botBlank(bot, 'model') && wrap('모델', <ChoiceField key="model" kind="model" ade={ade} runner={bot.runner_id} value={model} className={pickerClass} onChange={onModel} onBlur={onBlur} />)}
    {botBlank(bot, 'effort') && showsEffort(choices, model) && wrap('Effort', <ChoiceField key="effort" kind="effort" ade={ade} runner={bot.runner_id} model={model} value={effort} className={pickerClass} onChange={onEffort} onBlur={onBlur} />)}
  </>
}

// Saves on blur or Enter; used for the properties of an issue that already has a bot.
export function AssignOverrides({ issue, bot, update, wrap, pickerClass }: { issue: Row; bot: Row; update: (fields: Row) => void; wrap?: (label: string, node: ReactNode) => ReactNode; pickerClass?: string }) {
  const [draft, setDraft] = useState<{ model?: string; effort?: string }>({})
  const model = draft.model ?? String(issue.assign_model ?? '')
  const effort = draft.effort ?? String(issue.assign_effort ?? '')
  function commit() {
    const patch: Row = {
      ...(draft.model !== undefined && draft.model.trim() !== String(issue.assign_model ?? '') && { assign_model: draft.model.trim() || null }),
      ...(draft.effort !== undefined && draft.effort.trim() !== String(issue.assign_effort ?? '') && { assign_effort: draft.effort.trim() || null }),
    }
    setDraft({})
    if (Object.keys(patch).length) update(patch)
  }
  // A pick saves at once; typed text waits for blur.
  const pick = (field: 'model' | 'effort', value: string) => {
    const key = field === 'model' ? 'assign_model' : 'assign_effort'
    setDraft({})
    if (value !== String(issue[key] ?? '')) update({ [key]: value || null })
  }
  return <AssignFields bot={bot} model={model} effort={effort} wrap={wrap} pickerClass={pickerClass}
    onModel={(value, picked) => picked ? pick('model', value) : setDraft({ ...draft, model: value })}
    onEffort={(value, picked) => picked ? pick('effort', value) : setDraft({ ...draft, effort: value })} onBlur={commit} />
}
