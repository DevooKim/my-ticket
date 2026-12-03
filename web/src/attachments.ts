import { accountHeaders } from './account'

export const attachmentTypes = ['image/png', 'image/jpeg', 'image/webp', 'image/gif'] as const
export const attachmentAccept = attachmentTypes.join(',')
export const maxAttachmentBytes = 10 * 1024 * 1024

// Only same-origin attachment files are drawn inline; everything else in a description is shown as a link.
export const attachmentPath = /^\/api\/attachments\/[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}\/file$/

export const uploadErrors = {
  offline: '오프라인에서는 이미지를 올릴 수 없습니다',
  type: '이미지(png, jpeg, webp, gif)만 올릴 수 있습니다',
  size: '10MB를 넘는 파일은 올릴 수 없습니다',
  missing: '이슈가 아직 서버에 없습니다. 연결된 뒤에 다시 올려 주세요',
  failed: '이미지를 올리지 못했습니다',
} as const

export type UploadResult = { markdown: string } | { error: string }

// Markdown stays valid for names with brackets or parentheses (the server strips them too).
export function imageMarkdown(filename: string, url: string): string {
  return `![${filename.replace(/[[\]()\\]/g, '')}](${url})`
}

export function precheck(file: Pick<File, 'type' | 'size'>): string | undefined {
  if (!(attachmentTypes as readonly string[]).includes(file.type)) return uploadErrors.type
  if (file.size > maxAttachmentBytes) return uploadErrors.size
  return undefined
}

export const attachmentUrl = (id: string) => `/api/attachments/${id}/file`

// `id` names the file ahead of time, for a description that quotes it before the issue exists.
export async function uploadImage(issueId: string, file: File, online = navigator.onLine, id?: string): Promise<UploadResult> {
  if (!online) return { error: uploadErrors.offline }
  const invalid = precheck(file)
  if (invalid) return { error: invalid }
  const body = new FormData()
  body.set('issue_id', issueId)
  body.set('file', file, file.name)
  if (id) body.set('id', id)
  let response: Response
  try {
    response = await fetch('/api/attachments', { method: 'POST', body, headers: accountHeaders() })
  } catch {
    return { error: navigator.onLine ? uploadErrors.failed : uploadErrors.offline }
  }
  if (response.status === 413) return { error: uploadErrors.size }
  if (response.status === 415) return { error: uploadErrors.type }
  if (response.status === 404) return { error: uploadErrors.missing }
  // A retry after a lost answer finds its own file already stored.
  if (response.status === 409 && id) return { markdown: imageMarkdown(file.name, attachmentUrl(id)) }
  if (!response.ok) return { error: uploadErrors.failed }
  const made: unknown = await response.json()
  if (typeof made !== 'object' || made === null || !('url' in made) || typeof made.url !== 'string' || !attachmentPath.test(made.url)) {
    return { error: uploadErrors.failed }
  }
  const name = 'filename' in made && typeof made.filename === 'string' ? made.filename : file.name
  return { markdown: imageMarkdown(name, made.url) }
}

// Puts the image on its own line at the caret so the markdown renders as a block.
export function insertAt(value: string, index: number, markdown: string): { value: string; caret: number } {
  const at = Math.max(0, Math.min(index, value.length))
  const before = value.slice(0, at)
  const after = value.slice(at)
  const lead = before && !before.endsWith('\n') ? '\n' : ''
  const tail = after && !after.startsWith('\n') ? '\n' : ''
  const inserted = lead + markdown + tail
  return { value: before + inserted + after, caret: before.length + lead.length + markdown.length + tail.length }
}

// A new issue reaches the server a moment after the form closes, and the upload needs it there.
export async function uploadWhenOnServer(issueId: string, file: File, id: string, wait = 500, tries = 20): Promise<UploadResult> {
  for (let attempt = 1; ; attempt++) {
    const result = await uploadImage(issueId, file, navigator.onLine, id)
    if (!('error' in result) || result.error !== uploadErrors.missing || attempt >= tries) return result
    await new Promise(resolve => setTimeout(resolve, wait))
  }
}

// Drops the images that never uploaded, so the description does not keep links that lead nowhere.
export function withoutImages(description: string, ids: readonly string[]): string {
  let text = description
  for (const id of ids) text = text.replace(new RegExp(`!\\[[^\\]]*\\]\\(${attachmentUrl(id)}\\)`, 'g'), '')
  return text.replace(/\n{3,}/g, '\n\n').trim()
}
