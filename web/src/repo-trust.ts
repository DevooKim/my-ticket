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
