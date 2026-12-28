<script setup>
// PortfolioPanel.vue — your money and shares, with profit/loss (P&L) at the
// last traded price.
import { computed } from 'vue'
import { rupees } from '../format.js'

const props = defineProps({ portfolio: Object, lastPrices: Object })

const holdings = computed(() =>
  (props.portfolio?.holdings ?? [])
    .map((h) => {
      const qty = h.available_qty + h.blocked_qty
      const last = props.lastPrices[h.symbol] ?? h.avg_price_paise
      return { ...h, qty, pnl: (last - h.avg_price_paise) * qty }
    })
    .filter((h) => h.qty > 0),
)
</script>

<template>
  <section class="panel">
    <h2>Portfolio</h2>
    <template v-if="portfolio">
      <div class="balances">
        <div>
          <small class="muted">Available</small>
          <strong>{{ rupees(portfolio.available_paise) }}</strong>
        </div>
        <div>
          <small class="muted">Blocked in open orders</small>
          <strong>{{ rupees(portfolio.blocked_paise) }}</strong>
        </div>
      </div>
      <table>
        <thead>
          <tr><th>Symbol</th><th>Qty</th><th>Avg price</th><th>P&amp;L</th></tr>
        </thead>
        <tbody>
          <tr v-for="h in holdings" :key="h.symbol" :title="`${h.blocked_qty} blocked in sell orders`">
            <td>{{ h.symbol }}</td>
            <td>{{ h.qty }}</td>
            <td>{{ rupees(h.avg_price_paise) }}</td>
            <td :class="{ up: h.pnl > 0, down: h.pnl < 0 }">{{ rupees(h.pnl) }}</td>
          </tr>
          <tr v-if="!holdings.length">
            <td colspan="4" class="muted">No shares yet</td>
          </tr>
        </tbody>
      </table>
    </template>
  </section>
</template>
