// feed.js — the live WebSocket feed (order books and trades).
//
// The page connects to /ws on the same host it came from; in development
// Vite forwards that to the Go exchange (see vite.config.js). If the
// connection drops (for example, the exchange restarts), it reconnects
// after 1s, 2s, 4s … up to 10s.

export function connectFeed(symbols, { onMessage, onStatus }) {
  let socket
  let retryTimer
  let delay = 1000
  let stopped = false

  function open() {
    const scheme = location.protocol === 'https:' ? 'wss' : 'ws'
    socket = new WebSocket(`${scheme}://${location.host}/ws?symbols=${symbols.join(',')}`)
    socket.onopen = () => {
      delay = 1000
      onStatus('live')
    }
    socket.onmessage = (event) => onMessage(JSON.parse(event.data))
    socket.onclose = () => {
      if (stopped) return
      onStatus('reconnecting')
      retryTimer = setTimeout(open, delay)
      delay = Math.min(delay * 2, 10000)
    }
  }

  open()
  // Calling the returned function closes the feed for good (on logout).
  return () => {
    stopped = true
    clearTimeout(retryTimer)
    socket.close()
  }
}
