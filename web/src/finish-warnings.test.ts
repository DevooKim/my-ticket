import { describe, expect, it } from 'vitest'
import { finishWarnings } from './runs'

const commitBot = { actor_id: 'a', scope: 'commit', enabled: true }
const deployBot = { actor_id: 'b', scope: 'deploy', enabled: true }
const testWarning = '테스트 명령이 없어 테스트 없이 머지합니다'

describe('finishWarnings', () => {
  it.each([
    ['approval never warns', true, '', [commitBot], []],
    ['no approval without a test command', false, ' ', [commitBot], [testWarning]],
    ['no approval with a test command', false, 'make test', [commitBot], []],
    ['a deploy bot alone merges untested too', false, '', [deployBot], [testWarning]],
    ['a disabled bot runs nothing', false, '', [{ ...commitBot, enabled: false }], []],
  ])('%s', (_, approve, testCmd, bots, want) => {
    expect(finishWarnings(approve, testCmd, bots)).toEqual(want)
  })
})
