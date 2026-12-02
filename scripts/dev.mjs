import { spawn } from 'node:child_process'

const api = spawn('./bin/my-ticket-dev', {
  env: { ...process.env, MT_ADDR: `localhost:${process.env.PORT}` },
  stdio: 'inherit',
})
const web = spawn(process.execPath, ['node_modules/vite/bin/vite.js'], {
  cwd: 'web',
  stdio: 'inherit',
})

let stopping = false
function stop(code) {
  if (stopping) return
  stopping = true
  process.exitCode = code
  api.kill()
  web.kill()
}

process.once('SIGINT', () => stop(130))
process.once('SIGTERM', () => stop(143))
for (const child of [api, web]) {
  child.on('error', (error) => {
    console.error(error)
    stop(1)
  })
  child.on('exit', (code) => stop(code ?? 1))
}
