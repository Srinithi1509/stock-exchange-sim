<script setup>
// TradingView.vue — the trading screen. It owns the data and passes it down
// to small components (props); they report actions back up (events).
//
// Where the data comes from:
//   - REST (api.js):        symbols, trade history, and YOUR orders, trades, portfolio
//   - WebSocket (feed.js):  live order books and trades for every symbol
import { computed, onMounted, onUnmounted, ref } from 'vue'
import { api, isOpen } from '../api.js'
import { connectFeed } from '../feed.js'
import SymbolList from './SymbolList.vue'
import PriceChart from './PriceChart.vue'
import OrderBook from './OrderBook.vue'
import OrderForm from './OrderForm.vue'
import MarketTrades from './MarketTrades.vue'
import PortfolioPanel from './PortfolioPanel.vue'
import OrdersTable from './OrdersTable.vue'
import MyTrades from './MyTrades.vue'

const emit = defineEmits(['logout'])
const MAX_TRADES = 200 // market trades kept for the chart and the trade list

// ---- Market data (the same for everyone) ----
const symbols = ref([]) // [{ symbol, name, last_price_paise, change }]
const selected = ref('') // the symbol shown in the chart, book and order form
const books = ref({}) // symbol → latest BOOK_UPDATE from the feed
const trades = ref([]) // trades of the selected symbol, newest first
const lastTrade = ref(null) // the newest live trade (the chart listens to this)
const feedStatus = ref('connecting')

// ---- Your own data (REST, needs the login token) ----
const me = ref(null)
const portfolio = ref(null)
const orders = ref([])
const myTrades = ref([])
const pickedPrice = ref(null) // { price } clicked in the order book, for the order form

const book = computed(() => books.value[selected.value])
const lastPrices = computed(() => Object.fromEntries(symbols.value.map((s) => [s.symbol, s.last_price_paise])))
const openOrderIds = computed(() => new Set(orders.value.filter(isOpen).map((o) => o.id)))

// ---- Your data ----

// refreshMine reloads your portfolio, orders and trades.
async function refreshMine() {
  try {
    const [p, o, t] = await Promise.all([
      api('GET', '/portfolio'),
      api('GET', '/orders?limit=50'),
      api('GET', '/trades?limit=50'),
    ])
    portfolio.value = p
    orders.value = o.orders
    myTrades.value = t.trades
  } catch (e) {
    console.warn('refresh failed:', e.message)
  }
}

// The ledger saves a trade a moment AFTER the feed shows it, so we refresh
// a little later. At most one refresh waits at a time.
let refreshTimer = null
function refreshSoon(ms = 800) {
  if (refreshTimer) return
  refreshTimer = setTimeout(() => {
    refreshTimer = null
    refreshMine()
  }, ms)
}

// After you place or cancel an order: refresh now, and again shortly
// (a market order's leftover is cancelled by the engine a moment later).
function afterOrderChange() {
  refreshMine()
  refreshSoon()
}

// ---- Market trades of the selected symbol ----

// REST and the feed describe a trade a little differently; this makes them
// the same shape: { price_paise, quantity, time (milliseconds) }.
function toTrade(price_paise, quantity, time) {
  return { price_paise, quantity, time: Date.parse(time) }
}

async function loadTrades(symbol) {
  trades.value = [] // live trades that arrive while we wait are collected here
  try {
    const res = await api('GET', `/symbols/${symbol}/trades?limit=${MAX_TRADES}`)
    if (symbol !== selected.value) return // you picked another symbol meanwhile
    const history = res.trades.map((t) => toTrade(t.price_paise, t.quantity, t.executed_at))
    const newest = history.length ? history[0].time : 0
    // Keep the live trades that the (slightly older) history does not have yet.
    trades.value = [...trades.value.filter((t) => t.time > newest), ...history].slice(0, MAX_TRADES)
  } catch (e) {
    console.warn('loading trades failed:', e.message)
  }
}

function select(symbol) {
  selected.value = symbol
  pickedPrice.value = null
  loadTrades(symbol)
}

// ---- Live feed ----

function onFeedMessage(msg) {
  if (msg.type === 'BOOK_UPDATE') {
    books.value[msg.symbol] = msg
    return
  }
  if (msg.type !== 'TRADE') return

  const s = symbols.value.find((x) => x.symbol === msg.symbol)
  if (s) {
    s.change = Math.sign(msg.price_paise - s.last_price_paise) || s.change // ▲ or ▼
    s.last_price_paise = msg.price_paise
  }
  if (msg.symbol === selected.value) {
    const t = toTrade(msg.price_paise, msg.quantity, msg.timestamp)
    trades.value.unshift(t)
    trades.value.splice(MAX_TRADES) // keep only the newest MAX_TRADES
    lastTrade.value = t
  }
  // One of YOUR orders traded: your money and shares changed.
  if (openOrderIds.value.has(msg.buy_order_id) || openOrderIds.value.has(msg.sell_order_id)) {
    refreshSoon()
  }
}

function onFeedStatus(status) {
  // After a reconnect we may have missed trades, so load them again.
  if (status === 'live' && feedStatus.value === 'reconnecting') {
    loadTrades(selected.value)
    refreshMine()
  }
  feedStatus.value = status
}

// ---- Start and stop ----

let closeFeed = null
let pollTimer = null
let unmounted = false

onMounted(async () => {
  try {
    const [meRes, symRes] = await Promise.all([api('GET', '/me'), api('GET', '/symbols')])
    me.value = meRes
    symbols.value = symRes.symbols.map((s) => ({ ...s, change: 0 }))
  } catch (e) {
    console.warn('start failed:', e.message) // on 401, api.js has already logged you out
    return
  }
  if (unmounted) return // you logged out while we were loading

  closeFeed = connectFeed(
    symbols.value.map((s) => s.symbol),
    { onMessage: onFeedMessage, onStatus: onFeedStatus },
  )
  if (symbols.value.length) select(symbols.value[0].symbol)
  refreshMine()
  pollTimer = setInterval(refreshMine, 10_000) // safety net for anything we missed
})

onUnmounted(() => {
  unmounted = true
  closeFeed?.()
  clearInterval(pollTimer)
  clearTimeout(refreshTimer)
})
</script>

<template>
  <div class="app">
    <header class="topbar">
      <strong>Stock Exchange Simulator</strong>
      <span class="feed-status" :class="feedStatus">● {{ feedStatus }}</span>
      <span class="spacer"></span>
      <span v-if="me" class="muted">{{ me.name }} · {{ me.email }}</span>
      <button @click="emit('logout')">Log out</button>
    </header>

    <main class="layout">
      <SymbolList class="area-symbols" :symbols="symbols" :selected="selected" @select="select" />
      <PriceChart
        class="area-chart"
        :symbol="selected"
        :last-price="lastPrices[selected]"
        :trades="trades"
        :last-trade="lastTrade"
      />
      <OrderBook class="area-book" :book="book" @pick="(price) => (pickedPrice = { price })" />
      <OrderForm class="area-form" :symbol="selected" :picked-price="pickedPrice" @placed="afterOrderChange" />
      <PortfolioPanel class="area-portfolio" :portfolio="portfolio" :last-prices="lastPrices" />
      <OrdersTable class="area-orders" :orders="orders" @changed="afterOrderChange" />
      <MarketTrades class="area-trades" :trades="trades" />
      <MyTrades class="area-mytrades" :trades="myTrades" />
    </main>
  </div>
</template>
