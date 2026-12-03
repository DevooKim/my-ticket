import { describe, expect, it } from 'vitest'
import { approvalLine, approvalOf, finishSummary, projectSummary, type Approval } from './finish-steps'

// The same cases as the server's internal/steps and the Mac app's view.rs (SPEC §10.6).
describe('approvalLine', () => {
  it.each<[Approval, string]>([
    [{ base: 'main' }, '승인하면 main에 머지합니다'],
    [{ base: 'main', deploy: true }, '승인하면 main에 머지하고 배포합니다'],
    [{ base: 'main', push: true, deploy: true }, '승인하면 main에 머지하고 push한 뒤 배포합니다'],
    [{ base: 'trunk', squash: true }, '승인하면 trunk에 스쿼시 머지합니다'],
    [{ pullRequest: true, prNumber: 18, squash: true }, '승인하면 PR #18을 스쿼시 머지합니다'],
    [{ pullRequest: true, prNumber: 12, deploy: true }, '승인하면 PR #12를 머지하고 배포합니다'],
    [{ pullRequest: true }, '승인하면 PR을 머지합니다'],
    [{ pullRequest: true, prNumber: 3, push: true }, '승인하면 PR #3을 머지합니다'],
    [{ intoParent: true, base: 'mt/web-40', deploy: true }, '승인하면 상위 이슈의 브랜치에 머지합니다'],
    [{ base: 'main', botMerges: true, deploy: true }, '승인하면 봇이 main에 머지하고 배포합니다'],
    [{ pullRequest: true, prNumber: 7, test: true }, '승인하면 테스트하고 PR #7을 머지합니다'],
    [{ pullRequest: true, prNumber: 9, test: true, deploy: true }, '승인하면 테스트하고 PR #9를 머지한 뒤 배포합니다'],
    [{ pullRequest: true, prNumber: 10 }, '승인하면 PR #10을 머지합니다'],
  ])('%o', (approval, want) => {
    expect(approvalLine(approval)).toBe(want)
  })
})

describe('finishSummary', () => {
  it.each([
    [true, false, false, '승인 후 머지 · 로컬'],
    [false, true, true, '승인 없이 머지 · GitHub PR · 배포'],
    [true, true, false, '승인 후 머지 · GitHub PR'],
    [false, false, true, '승인 없이 머지 · 로컬 · 배포'],
  ])('%s %s %s', (approve, github, deploy, want) => {
    expect(finishSummary(approve, github, deploy)).toBe(want)
  })

  it('reads a project and its settings row, with the defaults when there is none', () => {
    expect(projectSummary({ id: 'p', merge_via: 'github', github_repo: 'acme/web' }, undefined)).toBe('승인 후 머지 · GitHub PR')
    expect(projectSummary({ id: 'p', merge_via: 'github', github_repo: null }, { approve: false, deploy_cmd: ' make deploy ' })).toBe('승인 없이 머지 · 로컬 · 배포')
  })
})

describe('approvalOf', () => {
  const local = { id: 'p1', default_branch: 'main', merge_via: 'local', merge_method: 'squash' }
  const github = { id: 'p2', default_branch: 'main', merge_via: 'github', github_repo: 'acme/web', merge_method: 'merge' }
  const commit = { actor_id: 'b1', scope: 'commit' }
  const deployBot = { actor_id: 'b2', scope: 'deploy' }
  const mine = { project_id: 'p1', approve: true, deploy_cmd: 'make deploy', push_after_merge: true }
  it('says the local steps of my bot', () => {
    expect(approvalLine(approvalOf({ base_branch: 'main' }, { id: 'i1' }, local, commit, mine))).toBe('승인하면 main에 스쿼시 머지하고 push한 뒤 배포합니다')
    expect(approvalLine(approvalOf({ base_branch: 'main' }, { id: 'i1' }, local, deployBot, mine))).toBe('승인하면 봇이 main에 스쿼시 머지하고 push한 뒤 배포합니다')
  })
  it('names a sub-issue going back into its parent', () => {
    expect(approvalLine(approvalOf({ base_branch: 'mt/web-1' }, { id: 'i2', parent_id: 'i1' }, local, commit, mine))).toBe('승인하면 상위 이슈의 브랜치에 머지합니다')
  })
  it('names the pull request, and a sub-issue into main goes through one', () => {
    const settings = { project_id: 'p2', approve: false, test_cmd: 'make test' }
    expect(approvalLine(approvalOf({ base_branch: 'main', pr_number: 18 }, { id: 'i3' }, github, commit, settings))).toBe('승인하면 테스트하고 PR #18을 머지합니다')
    expect(approvalLine(approvalOf({ base_branch: 'main' }, { id: 'i4', parent_id: 'i3' }, github, deployBot, settings))).toBe('승인하면 PR을 머지합니다')
  })
  it('tells only the merge for another member\'s bot', () => {
    expect(approvalLine(approvalOf({ base_branch: 'main' }, { id: 'i1' }, local, undefined, mine))).toBe('승인하면 main에 스쿼시 머지합니다')
  })
})
