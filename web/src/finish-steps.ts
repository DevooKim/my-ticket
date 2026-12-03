import type { Row } from './store/model'

// The words for a project's finish steps (SPEC §8.6, §10.6). The server's
// internal/steps and the Mac app's view.rs say the same with the same rules.

// What happens when a run waiting for review is approved.
export interface Approval {
  // A sub-issue merging back into its parent's branch.
  intoParent?: boolean
  // Merged on GitHub; prNumber is 0 until the pull request is open.
  pullRequest?: boolean
  prNumber?: number
  squash?: boolean
  base?: string
  // A scope `deploy` bot merges a local run by itself.
  botMerges?: boolean
  // The runner tests first: a run that went on without approval came to review because its checks failed.
  test?: boolean
  push?: boolean
  deploy?: boolean
}

// The object particle after a number as Korean reads it: 을 after 일, 삼, 육, 칠, 팔, 영, 십, 를 after 이, 사, 오, 구.
export const objectParticle = (n: number) => [2, 4, 5, 9].includes(n % 10) ? '를' : '을'

// Steps in order: "머지합니다", "머지하고 배포합니다", "머지하고 push한 뒤 배포합니다".
function chain(verbs: readonly string[]): string {
  return verbs.map((verb, i) => verb + (i === verbs.length - 1 ? '합니다' : i === verbs.length - 2 && verbs.length > 2 ? '한 뒤 ' : '하고 ')).join('')
}

// The sentence next to 승인: "승인하면 main에 머지하고 배포합니다".
export function approvalLine(a: Approval): string {
  if (a.intoParent) return '승인하면 상위 이슈의 브랜치에 머지합니다'
  const merge = a.squash ? '스쿼시 머지' : '머지'
  const verbs: string[] = []
  if (a.test) verbs.push('테스트')
  if (a.pullRequest && a.prNumber) verbs.push(`PR #${a.prNumber}${objectParticle(a.prNumber)} ${merge}`)
  else if (a.pullRequest) verbs.push(`PR을 ${merge}`)
  else verbs.push(`${a.base || '기본 브랜치'}에 ${merge}`)
  if (a.push && !a.pullRequest) verbs.push('push')
  if (a.deploy) verbs.push('배포')
  return `승인하면 ${a.botMerges ? '봇이 ' : ''}${chain(verbs)}`
}

// A project's one line in the lists (SPEC §10.2).
export function finishSummary(approve: boolean, github: boolean, deploy: boolean): string {
  return [approve ? '승인 후 머지' : '승인 없이 머지', github ? 'GitHub PR' : '로컬', deploy ? '배포' : ''].filter(Boolean).join(' · ')
}

const text = (value: unknown) => typeof value === 'string' ? value.trim() : ''

// The account's own run settings, or the defaults: approval, no commands, no push (SPEC §6.1).
export interface Steps { approve: boolean; test: string; deploy: string; push: boolean }

export function stepsOf(row: Row | undefined): Steps {
  return { approve: row?.approve !== false, test: text(row?.test_cmd), deploy: text(row?.deploy_cmd), push: row?.push_after_merge === true }
}

export const mergesOnGitHub = (project: Row | undefined) => project?.merge_via === 'github' && text(project.github_repo) !== ''

export function projectSummary(project: Row, settings: Row | undefined): string {
  const steps = stepsOf(settings)
  return finishSummary(steps.approve, mergesOnGitHub(project), steps.deploy !== '')
}

// What approving a run does. The run settings are the bot owner's: the reader
// has them when it owns the bot, as the reviewer of a bot's issue does; for
// another's bot only the merge is told.
export function approvalOf(run: Row, issue: Row, project: Row, bot: Row | undefined, settings: Row | undefined): Approval {
  const base = text(run.base_branch)
  const defaultBranch = text(project.default_branch) || 'main'
  const a: Approval = { base: base || defaultBranch, squash: project.merge_method === 'squash' }
  if (issue.parent_id != null && base !== '' && base !== defaultBranch) return { ...a, intoParent: true }
  a.pullRequest = mergesOnGitHub(project)
  if (typeof run.pr_number === 'number') a.prNumber = run.pr_number
  if (!bot) return a
  const steps = stepsOf(settings)
  const deployBot = bot.scope === 'deploy'
  return { ...a, botMerges: deployBot && !a.pullRequest, test: !steps.approve && !deployBot && steps.test !== '', push: steps.push, deploy: steps.deploy !== '' }
}
