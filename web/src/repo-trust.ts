import { adeNames } from './runs'
import { object, type Row } from './store/model'

export type TrustResult = { ade: string; result: string; reason?: string }

const trustWords: Readonly<Record<string, string>> = { registered: '등록됨', trusted: '이미 신뢰됨', unsupported: '지원 안 함' }

// The runner's last answer to a trust request: one entry per ADE it has (SPEC §8.4).
export function trustResults(repo: Row): TrustResult[] | undefined {
  if (typeof repo.trust !== 'string') return undefined
  try {
    const value: unknown = JSON.parse(repo.trust)
    if (!Array.isArray(value)) return undefined
    return value.filter((item): item is TrustResult => object(item) && typeof item.ade === 'string' && typeof item.result === 'string')
  } catch {
    return undefined
  }
}

export function trustText({ ade, result, reason }: TrustResult): string {
  const name = adeNames[ade] ?? ade
  if (result === 'failed') return `${name} 실패${reason ? `: ${reason}` : ''}`
  return `${name} ${trustWords[result] ?? result}`
}

// One line for a repository row: the ADEs that trust the folder, then any that failed or cannot be registered.
export function trustSummary(results: readonly TrustResult[]): { text: string; failed: boolean } {
  const name = (ade: string) => adeNames[ade] ?? ade
  const done = results.filter(item => item.result === 'registered' || item.result === 'trusted').map(item => name(item.ade))
  const failed = results.filter(item => item.result === 'failed')
  const parts = [
    ...(done.length ? [`${done.join(', ')} 폴더 신뢰 등록됨`] : []),
    ...failed.map(item => `${name(item.ade)} 폴더 신뢰 실패${item.reason ? `: ${item.reason}` : ''}`),
    ...results.filter(item => item.result === 'unsupported').map(item => `${name(item.ade)} 지원 안 함`),
  ]
  return { text: parts.join(' · '), failed: failed.length > 0 }
}
