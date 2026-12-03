import { accountHeaders } from './account'

// The server's answer to a request it refused: the status and its one-line reason (an English sentence that
// `rejectionText` turns into screen words).
export class ApiError extends Error {
  constructor(readonly status: number, readonly reason = '') {
    super(`HTTP ${status}`)
  }
}

// Tokens and runners are not synced tables (SPEC §6.1), so these screens call the API directly and need a connection.
export async function api(method: 'GET' | 'POST' | 'DELETE', path: string, body?: object): Promise<unknown> {
  const response = await fetch(path, {
    method,
    cache: 'no-store',
    signal: AbortSignal.timeout(15_000),
    headers: { ...accountHeaders(), ...(body && { 'Content-Type': 'application/json' }) },
    ...(body && { body: JSON.stringify(body) }),
  })
  if (!response.ok) throw new ApiError(response.status, (await response.text().catch(() => '')).trim())
  return response.status === 204 ? undefined : response.json()
}
