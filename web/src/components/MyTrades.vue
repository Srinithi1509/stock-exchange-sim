<script setup>
// MyTrades.vue — your latest trades. They come from the ledger's database,
// so they appear a moment after the live feed shows the trade.
import { clock, rupees } from '../format.js'

defineProps({ trades: Array })
</script>

<template>
  <section class="panel">
    <h2>My trades</h2>
    <div class="scroll">
      <table>
        <thead>
          <tr><th>Time</th><th>Symbol</th><th>Side</th><th>Price</th><th>Qty</th><th>Value</th></tr>
        </thead>
        <tbody>
          <tr v-for="t in trades" :key="t.id">
            <td class="muted">{{ clock(t.executed_at) }}</td>
            <td>{{ t.symbol }}</td>
            <td :class="t.side === 'BUY' ? 'up' : 'down'">{{ t.side }}</td>
            <td>{{ rupees(t.price_paise) }}</td>
            <td>{{ t.quantity }}</td>
            <td>{{ rupees(t.price_paise * t.quantity) }}</td>
          </tr>
          <tr v-if="!trades.length">
            <td colspan="6" class="muted">No trades yet</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>
