<script setup>
// MarketTrades.vue — the latest trades of the selected symbol (everyone's).
// Green = higher than the trade before it, red = lower.
import { computed } from 'vue'
import { clock, rupees } from '../format.js'

const props = defineProps({ trades: Array }) // newest first
const shown = computed(() => props.trades.slice(0, 30))

function direction(i) {
  const older = props.trades[i + 1]
  if (!older) return ''
  const price = props.trades[i].price_paise
  return price > older.price_paise ? 'up' : price < older.price_paise ? 'down' : ''
}
</script>

<template>
  <section class="panel">
    <h2>Market trades</h2>
    <table>
      <thead>
        <tr><th>Time</th><th>Price</th><th>Qty</th></tr>
      </thead>
      <tbody>
        <tr v-for="(t, i) in shown" :key="i">
          <td class="muted">{{ clock(t.time) }}</td>
          <td :class="direction(i)">{{ rupees(t.price_paise) }}</td>
          <td>{{ t.quantity }}</td>
        </tr>
        <tr v-if="!trades.length">
          <td colspan="3" class="muted">No trades yet</td>
        </tr>
      </tbody>
    </table>
  </section>
</template>
