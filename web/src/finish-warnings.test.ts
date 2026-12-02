import { describe, expect, it } from 'vitest'
import { finishWarnings } from './runs'

const commitBot = { actor_id: 'a', scope: 'commit', enabled: true }
const deployBot = { actor_id: 'b', scope: 'deploy', enabled: true }
const testWarning = '테스트 명령이 없어 테스트 없이 머지합니다'
const deployWarning = '배포 명령이 없어 배포하지 않습니다'

describe('finishWarnings', () => {
  it.each([
    ['review never warns', 'review', '', '', [commitBot], []],
    ['merge without a test command', 'merge', ' ', '', [commitBot], [testWarning]],
    ['merge with a test command', 'merge', 'make test', '', [commitBot], []],
    ['deploy without commands', 'deploy', '', '', [commitBot, deployBot], [testWarning, deployWarning]],
    ['only deploy bots test and deploy by themselves', 'deploy', '', '', [deployBot], []],
    ['a disabled commit bot runs nothing', 'merge', '', '', [{ ...commitBot, enabled: false }], []],
  ])('%s', (_, finish, testCmd, deployCmd, bots, want) => {
    expect(finishWarnings(finish, testCmd, deployCmd, bots)).toEqual(want)
  })

  it('a pull request is merged on GitHub, so nothing runs here', () => {
    expect(finishWarnings('merge', '', '', [commitBot], 'github')).toEqual([])
  })
})
