import { isOpenRun } from './runs'
import type { Row } from './store/model'

// The execution tools by the names people know them by (SPEC §8.5).
const toolNames: Readonly<Record<string, string>> = { tern: 'Tern', herdr: 'Herdr' }
export const toolName = (tool: unknown) => toolNames[String(tool)] ?? String(tool ?? '')

// Brings a run's terminal up, typed on its runner's machine. A run keeps the tool it was started with.
const attachCommands: Readonly<Record<string, string>> = { tern: 'tern focus', herdr: 'hc attach' }
export function attachCommand(run: Row): string | undefined {
  const command = attachCommands[String(run.tool)]
  if (!command || typeof run.terminal !== 'string' || !run.terminal) return undefined
  // "mt:" marks a Tern the runner keeps apart; only mt on that machine knows where it is.
  return run.terminal.startsWith('mt:') ? `mt open ${run.terminal.slice(3)}` : `${command} ${run.terminal}`
}

// Whether there is a terminal to look at: while the run is open, and for a failed one until the next attempt starts or
// the issue is closed (SPEC §8.6). Tern shows an ended terminal's last screen; Herdr attaches to live ones only.
export function terminalStays(run: Row, latest: boolean, issue: Row | undefined): boolean {
  return isOpenRun(run) || (run.state === 'failed' && run.tool === 'tern' && latest
    && issue !== undefined && issue.status !== 'done' && issue.status !== 'canceled')
}

export const terminalQuestion = '터미널에서 확인 필요'

// What the runner writes above a terminal's screen, a blank line between the two: a dialog that waits for a person,
// and an agent that failed.
const screenHeads = [terminalQuestion, 'ADE 오류', '에이전트가 시작하지 못함']

export function splitScreen(body: string): { head: string; screen: string } {
  const gap = body.indexOf('\n\n')
  if (gap < 0 || !screenHeads.some(head => body.startsWith(head))) return { head: body, screen: '' }
  return { head: body.slice(0, gap), screen: body.slice(gap + 2) }
}

export type MenuChoice = { key: string; label: string }

// How many lines agents put under a menu, such as "Esc to cancel".
const underMenu = 4

// The choices of the numbered menu at the end of a terminal's screen ("❯ 1. Yes"), which agents pick by the number
// alone. The cursor on one of them tells a menu from a numbered list in the text.
export function menuChoices(screen: string): MenuChoice[] {
  let choices: MenuChoice[] = []
  let cursor = false
  let column = 0
  let below = 0
  for (const framed of screen.split('\n')) {
    const line = framed.replace(/[│┃]/g, ' ').trimEnd()
    const match = /^(\s*([❯›>]?)\s*(\d+)[.)]\s+)(\S.*)$/u.exec(line)
    const last = choices.at(-1)
    if (match) {
      const [, before = '', mark, key = '', label = ''] = match
      if (key === '1') { choices = []; cursor = false }
      if (Number(key) !== choices.length + 1) continue
      choices.push({ key, label })
      cursor ||= Boolean(mark)
      column = before.length
      below = 0
    } else if (last && column && line.search(/\S/) >= column) {
      // The terminal wrapped the choice, or its description follows.
      last.label += ` ${line.trim()}`
    } else if (line) {
      column = 0
      below++
    }
  }
  return cursor && choices.length > 1 && choices.length < 10 && below <= underMenu ? choices : []
}
