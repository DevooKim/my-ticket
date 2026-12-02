import { expect, test, vi } from 'vitest'
import { attachmentPath, imageMarkdown, insertAt, precheck, uploadErrors, uploadImage } from './attachments'

const png = (size = 10, type = 'image/png') => new File([new Uint8Array(size)], 'shot.png', { type })

test('rejects what the server would reject, with a reason', () => {
  expect(precheck(png())).toBeUndefined()
  expect(precheck(png(10, 'application/pdf'))).toBe(uploadErrors.type)
  expect(precheck(png(10, 'image/svg+xml'))).toBe(uploadErrors.type)
  expect(precheck(png(10 * 1024 * 1024 + 1))).toBe(uploadErrors.size)
  expect(precheck(png(10 * 1024 * 1024))).toBeUndefined()
})

test('offline uploads are refused without a request', async () => {
  const fetchSpy = vi.spyOn(globalThis, 'fetch')
  expect(await uploadImage('issue', png(), false)).toEqual({ error: uploadErrors.offline })
  expect(fetchSpy).not.toHaveBeenCalled()
  fetchSpy.mockRestore()
})

test('maps server answers to messages and a markdown image', async () => {
  const url = '/api/attachments/01938240-6c00-7000-8000-000000000009/file'
  const answer = (status: number, body: unknown) => vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(Response.json(body, { status }))
  answer(201, { id: 'x', filename: 'a[1].png', url })
  expect(await uploadImage('issue', png(), true)).toEqual({ markdown: `![a1.png](${url})` })
  answer(413, {})
  expect(await uploadImage('issue', png(), true)).toEqual({ error: uploadErrors.size })
  answer(415, {})
  expect(await uploadImage('issue', png(), true)).toEqual({ error: uploadErrors.type })
  answer(404, {})
  expect(await uploadImage('issue', png(), true)).toEqual({ error: uploadErrors.missing })
  answer(201, { url: 'https://example.com/x.png' })
  expect(await uploadImage('issue', png(), true)).toEqual({ error: uploadErrors.failed })
  vi.restoreAllMocks()
})

test('only same-origin attachment files are inline images', () => {
  expect(attachmentPath.test('/api/attachments/01938240-6c00-7000-8000-000000000009/file')).toBe(true)
  for (const bad of ['https://evil.example/api/attachments/01938240-6c00-7000-8000-000000000009/file', '//evil.example/x.png',
    '/api/attachments/../../x/file', '/api/attachments/01938240-6c00-7000-8000-000000000009/file?x=1', '/api/sync/bootstrap']) {
    expect(attachmentPath.test(bad)).toBe(false)
  }
})

test('inserts an image on its own line', () => {
  const md = imageMarkdown('a.png', '/u')
  expect(insertAt('', 0, md)).toEqual({ value: md, caret: md.length })
  expect(insertAt('hello', 5, md).value).toBe(`hello\n${md}`)
  expect(insertAt('hello world', 5, md).value).toBe(`hello\n${md}\n world`)
  expect(insertAt('a\n', 2, md).value).toBe(`a\n${md}`)
  expect(insertAt('abc', 99, md).value).toBe(`abc\n${md}`)
})
