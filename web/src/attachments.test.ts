import { expect, test, vi } from 'vitest'
import { attachmentPath, attachmentUrl, imageMarkdown, insertAt, precheck, uploadErrors, uploadImage, uploadWhenOnServer, withoutImages } from './attachments'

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

const named = '01938240-6c00-7000-8000-00000000000a'

test('an upload can name its file, and a retry that finds the file already stored counts as done', async () => {
  const spy = vi.spyOn(globalThis, 'fetch').mockResolvedValueOnce(Response.json({ url: attachmentUrl(named), filename: 'shot.png' }, { status: 201 }))
  expect(await uploadImage('issue', png(), true, named)).toEqual({ markdown: `![shot.png](${attachmentUrl(named)})` })
  const sent = spy.mock.calls[0]?.[1]?.body
  expect(sent instanceof FormData && sent.get('id')).toBe(named)
  spy.mockResolvedValueOnce(Response.json({}, { status: 409 }))
  expect(await uploadImage('issue', png(), true, named)).toEqual({ markdown: `![shot.png](${attachmentUrl(named)})` })
  spy.mockResolvedValueOnce(Response.json({}, { status: 409 }))
  expect(await uploadImage('issue', png(), true)).toEqual({ error: uploadErrors.failed })
  vi.restoreAllMocks()
})

test('waits for a new issue to reach the server before giving up', async () => {
  vi.stubGlobal('navigator', { onLine: true })
  const spy = vi.spyOn(globalThis, 'fetch')
  spy.mockResolvedValueOnce(Response.json({}, { status: 404 })).mockResolvedValueOnce(Response.json({}, { status: 404 }))
    .mockResolvedValueOnce(Response.json({ url: attachmentUrl(named), filename: 'shot.png' }, { status: 201 }))
  expect(await uploadWhenOnServer('issue', png(), named, 0)).toEqual({ markdown: `![shot.png](${attachmentUrl(named)})` })
  expect(spy).toHaveBeenCalledTimes(3)
  spy.mockReset().mockImplementation(() => Promise.resolve(Response.json({}, { status: 404 })))
  expect(await uploadWhenOnServer('issue', png(), named, 0, 3)).toEqual({ error: uploadErrors.missing })
  expect(spy).toHaveBeenCalledTimes(3)
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test('a failed image comes out of the description and the rest stays', () => {
  const other = '01938240-6c00-7000-8000-00000000000b'
  const text = `먼저 보세요\n![a.png](${attachmentUrl(named)})\n\n![b.png](${attachmentUrl(other)})\n끝`
  expect(withoutImages(text, [named])).toBe(`먼저 보세요\n\n![b.png](${attachmentUrl(other)})\n끝`)
  expect(withoutImages(text, [named, other])).toBe('먼저 보세요\n\n끝')
  expect(withoutImages('설명', [named])).toBe('설명')
})
