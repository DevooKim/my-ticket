// The server pings an idle socket every 20s (SPEC §7.2). Hearing nothing for this long means the path is dead
// even though the browser still reports the socket as open, which is what a sleeping phone or a dropped proxy looks like.
export const silenceLimit = 45_000

export class SilenceWatch {
  private timer?: ReturnType<typeof setTimeout>

  constructor(private readonly onSilent: () => void, private readonly limit = silenceLimit) {}

  /** Call on every sign of life from the server, and once when the socket is created. */
  touch() {
    clearTimeout(this.timer)
    this.timer = setTimeout(this.onSilent, this.limit)
  }

  stop() {
    clearTimeout(this.timer)
    this.timer = undefined
  }
}

type Abandonable = {
  onopen: unknown
  onmessage: unknown
  onclose: unknown
  onerror: unknown
  close(): void
}

/**
 * Gives up on a socket that may never report its own close. Its handlers go first so a late
 * `onclose` cannot act on state that already belongs to a newer socket.
 */
export function abandon(ws: Abandonable) {
  ws.onopen = ws.onmessage = ws.onclose = ws.onerror = null
  try {
    ws.close()
  } catch {
    // Closing a socket that is already gone has nothing left to do.
  }
}
