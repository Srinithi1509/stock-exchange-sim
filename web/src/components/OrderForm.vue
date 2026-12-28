<script setup>
// OrderForm.vue — place a BUY or SELL, LIMIT or MARKET order.
import { computed, ref, watch } from 'vue'
import { api } from '../api.js'
import { plainRupees, rupees, toPaise } from '../format.js'

const props = defineProps({
  symbol: String,
  pickedPrice: Object, // { price } clicked in the order book (a new object each click)
})
const emit = defineEmits(['placed'])

const side = ref('BUY')
const type = ref('LIMIT')
const price = ref('') // rupees as typed, e.g. "3500.05"
const quantity = ref(1)
const result = ref(null) // { ok, text } shown under the button
const busy = ref(false)

// A price clicked in the order book is copied into the form.
watch(
  () => props.pickedPrice,
  (picked) => {
    if (!picked) return
    type.value = 'LIMIT'
    price.value = plainRupees(picked.price)
  },
)

// Another symbol: the old price makes no sense any more.
watch(
  () => props.symbol,
  () => {
    price.value = ''
    result.value = null
  },
)

const pricePaise = computed(() => toPaise(price.value))
const total = computed(() => (pricePaise.value && quantity.value > 0 ? pricePaise.value * quantity.value : null))

async function submit() {
  result.value = null
  const order = { symbol: props.symbol, side: side.value, type: type.value, quantity: Number(quantity.value) }
  if (type.value === 'LIMIT') {
    if (pricePaise.value === null) {
      result.value = { ok: false, text: 'Enter a price like 3500.05' }
      return
    }
    order.price_paise = pricePaise.value
  }

  busy.value = true
  try {
    const res = await api('POST', '/orders', order)
    result.value = { ok: true, text: `Order #${res.order_id} accepted` }
    emit('placed')
  } catch (e) {
    result.value = { ok: false, text: e.message }
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="panel">
    <h2>New order · {{ symbol }}</h2>
    <form class="order-form" @submit.prevent="submit">
      <div class="toggle">
        <button type="button" :class="{ on: side === 'BUY', buy: side === 'BUY' }" @click="side = 'BUY'">Buy</button>
        <button type="button" :class="{ on: side === 'SELL', sell: side === 'SELL' }" @click="side = 'SELL'">Sell</button>
      </div>
      <div class="toggle">
        <button type="button" :class="{ on: type === 'LIMIT' }" @click="type = 'LIMIT'">Limit</button>
        <button type="button" :class="{ on: type === 'MARKET' }" @click="type = 'MARKET'">Market</button>
      </div>

      <label v-if="type === 'LIMIT'">
        Price (₹)
        <input v-model="price" name="price" inputmode="decimal" placeholder="e.g. 3500.05" />
      </label>
      <label>
        Quantity
        <input v-model.number="quantity" name="quantity" type="number" min="1" step="1" />
      </label>

      <p v-if="type === 'LIMIT'" class="muted small">
        {{ side === 'BUY' ? 'Money blocked' : 'Order value' }}: {{ total ? rupees(total) : '–' }}
      </p>
      <p v-else class="muted small">
        Trades at once at the best prices. Any part that cannot trade at once is cancelled.
      </p>

      <button class="submit" :class="side === 'BUY' ? 'buy' : 'sell'" :disabled="busy || !symbol">
        {{ side === 'BUY' ? 'Buy' : 'Sell' }} {{ symbol }}
      </button>
      <p v-if="result" :class="result.ok ? 'ok' : 'error'">{{ result.text }}</p>
    </form>
  </section>
</template>
