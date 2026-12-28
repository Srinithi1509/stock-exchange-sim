// api.js — talking to the Go exchange over REST (JSON over HTTP).
//
// The login token (JWT) is kept in sessionStorage: it survives a page
// refresh, and every browser tab has its OWN copy. (localStorage would be
// shared by all tabs: logging in as Bob in tab 2 would silently turn tab 1
// into Bob too.) So two tabs can be two users, e.g. a buyer and a seller.
// Any script on the page could read the token; the safer upgrade (an
// HttpOnly cookie) is a Phase 6 idea.

const TOKEN_KEY = 'token'
let onUnauthorized = () => {}

export function getToken() {
  return sessionStorage.getItem(TOKEN_KEY)
}

export function setToken(token) {
  if (token) sessionStorage.setItem(TOKEN_KEY, token)
  else sessionStorage.removeItem(TOKEN_KEY)
}

// whenUnauthorized sets what happens when the server answers 401
// (token expired or invalid). App.vue uses it to log the user out.
export function whenUnauthorized(fn) {
  onUnauthorized = fn
}

// api sends one request to /api/v1/... and returns the JSON response.
// If the server answers with an error, it throws an Error carrying the
// server's message, e.g. "Available balance is lower than required ₹35,000.00".
export async function api(method, path, body) {
  const headers = { 'Content-Type': 'application/json' }
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`

  const res = await fetch(`/api/v1${path}`, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const data = await res.json().catch(() => ({})) // some errors have no JSON body
  if (res.status === 401 && token) onUnauthorized()
  if (!res.ok) throw new Error(data.error?.message ?? `HTTP ${res.status}`)
  return data
}

// isOpen: can this order still trade (and be cancelled)?
export function isOpen(order) {
  return order.status === 'OPEN' || order.status === 'PARTIALLY_FILLED'
}
