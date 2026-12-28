// format.js — money and time helpers.
//
// Like the Go backend, the UI keeps money as whole paise (integers) and never
// does money math with decimals: in JavaScript too, 0.1 + 0.2 !== 0.3.

// rupees(350005) → "₹3,500.05"  (Indian grouping: ₹10,00,000.00)
export function rupees(paise) {
  if (paise == null) return '–'
  const sign = paise < 0 ? '-' : ''
  const abs = Math.abs(paise)
  const whole = Math.floor(abs / 100).toLocaleString('en-IN')
  const fraction = String(abs % 100).padStart(2, '0')
  return `${sign}₹${whole}.${fraction}`
}

// plainRupees(350005) → "3500.05"  (for input boxes)
export function plainRupees(paise) {
  return `${Math.floor(paise / 100)}.${String(paise % 100).padStart(2, '0')}`
}

// toPaise("3500.05") → 350005, by reading the text (no decimal math).
// Returns null if the text is not an amount with at most 2 decimals.
export function toPaise(text) {
  const match = /^(\d+)(?:\.(\d{1,2}))?$/.exec(String(text).trim())
  if (!match) return null
  return Number(match[1]) * 100 + Number((match[2] ?? '').padEnd(2, '0'))
}

// clock(time) → "15:45:07" in the browser's time zone.
// time can be an ISO string from the server or milliseconds.
export function clock(time) {
  return new Date(time).toLocaleTimeString('en-IN', { hour12: false })
}
