<script setup>
// PriceChart.vue — a candlestick chart of the selected symbol's trades.
// One candle = 10 seconds: open = first price, close = last price,
// high / low = highest / lowest price in those 10 seconds.
import { onMounted, onUnmounted, ref, watch } from 'vue'
import { CandlestickSeries, createChart } from 'lightweight-charts'
import { rupees } from '../format.js'

const props = defineProps({
  symbol: String,
  lastPrice: Number,
  trades: Array, // newest first
  lastTrade: Object, // changes on every live trade
})

const BAR_SECONDS = 10
// The chart library shows times as UTC. Moving every time by our offset
// makes the axis show local time (IST).
const TZ_SHIFT = -new Date().getTimezoneOffset() * 60

const container = ref(null)
let chart = null
let series = null
let bars = [] // the candles on screen, oldest first

// addToBars puts one trade into its 10-second candle and returns that candle
// (or null if the trade is older than the last candle).
function addToBars(trade) {
  const seconds = Math.floor(trade.time / 1000) + TZ_SHIFT
  const time = seconds - (seconds % BAR_SECONDS)
  const price = trade.price_paise / 100 // the chart needs plain numbers (display only)
  const last = bars[bars.length - 1]
  if (last && time < last.time) return null
  if (last && time === last.time) {
    last.high = Math.max(last.high, price)
    last.low = Math.min(last.low, price)
    last.close = price
    return last
  }
  const bar = { time, open: price, high: price, low: price, close: price }
  bars.push(bar)
  return bar
}

// redraw builds every candle again from the trade list.
function redraw() {
  bars = []
  for (let i = props.trades.length - 1; i >= 0; i--) addToBars(props.trades[i]) // oldest first
  series.setData(bars.map((b) => ({ ...b }))) // copies: the chart keeps its own
  chart.timeScale().scrollToRealTime()
}

onMounted(() => {
  chart = createChart(container.value, {
    autoSize: true, // follow the size of the container
    layout: { background: { color: 'transparent' }, textColor: '#8b97a7' },
    grid: { vertLines: { color: '#1f2733' }, horzLines: { color: '#1f2733' } },
    timeScale: { timeVisible: true, secondsVisible: true, barSpacing: 14 }, // wider candles
  })
  series = chart.addSeries(CandlestickSeries, {
    upColor: '#22c55e',
    downColor: '#ef4444',
    wickUpColor: '#22c55e',
    wickDownColor: '#ef4444',
    borderVisible: false,
    priceFormat: { type: 'price', precision: 2, minMove: 0.05 },
  })
  redraw()
})

onUnmounted(() => chart.remove())

// A new trade list (another symbol, or the history arrived): redraw everything.
watch(() => props.trades, redraw)

// One live trade: update just the last candle (much cheaper than redraw).
watch(
  () => props.lastTrade,
  (trade) => {
    const bar = trade && addToBars(trade)
    if (bar) series.update({ ...bar })
  },
)
</script>

<template>
  <section class="panel chart-panel">
    <h2>
      {{ symbol }} <span class="price">{{ rupees(lastPrice) }}</span>
    </h2>
    <div ref="container" class="chart"></div>
    <p v-if="!trades.length" class="chart-empty muted">No trades yet. Place a buy and a sell at the same price!</p>
  </section>
</template>
