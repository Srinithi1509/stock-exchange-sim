<script setup>
// OrderBook.vue — the top 10 price levels on each side.
// Sellers (asks, red) on top, buyers (bids, green) below, so the two best
// prices meet in the middle with the spread between them. The bar behind a
// row shows its quantity compared with the biggest level.
// Click a row to copy its price into the order form.
import { computed } from 'vue'
import { rupees } from '../format.js'

const props = defineProps({ book: Object })
const emit = defineEmits(['pick'])

const asks = computed(() => [...(props.book?.asks ?? [])].reverse()) // best ask at the bottom
const bids = computed(() => props.book?.bids ?? []) // best bid at the top
const biggest = computed(() =>
  Math.max(1, ...asks.value.map((l) => l.quantity), ...bids.value.map((l) => l.quantity)),
)
const spread = computed(() => {
  const bestAsk = props.book?.asks?.[0]
  const bestBid = props.book?.bids?.[0]
  return bestAsk && bestBid ? bestAsk.price_paise - bestBid.price_paise : null
})

// depth sets the CSS variable that draws the bar behind the row.
function depth(level) {
  return { '--depth': `${(level.quantity / biggest.value) * 100}%` }
}
</script>

<template>
  <section class="panel">
    <h2>Order book</h2>
    <table class="book">
      <thead>
        <tr><th>Price</th><th>Qty</th><th>Orders</th></tr>
      </thead>
      <tbody>
        <tr
          v-for="l in asks"
          :key="'ask' + l.price_paise"
          class="ask"
          :style="depth(l)"
          title="Click to use this price"
          @click="emit('pick', l.price_paise)"
        >
          <td class="down">{{ rupees(l.price_paise) }}</td>
          <td>{{ l.quantity }}</td>
          <td>{{ l.orders }}</td>
        </tr>
        <tr class="spread">
          <td colspan="3">{{ spread === null ? 'No spread (one side is empty)' : `Spread ${rupees(spread)}` }}</td>
        </tr>
        <tr
          v-for="l in bids"
          :key="'bid' + l.price_paise"
          class="bid"
          :style="depth(l)"
          title="Click to use this price"
          @click="emit('pick', l.price_paise)"
        >
          <td class="up">{{ rupees(l.price_paise) }}</td>
          <td>{{ l.quantity }}</td>
          <td>{{ l.orders }}</td>
        </tr>
      </tbody>
    </table>
  </section>
</template>
