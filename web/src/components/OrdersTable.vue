<script setup>
// OrdersTable.vue — your latest orders. Open ones have a Cancel button.
import { ref } from 'vue'
import { api, isOpen } from '../api.js'
import { clock, rupees } from '../format.js'

defineProps({ orders: Array })
const emit = defineEmits(['changed'])
const error = ref('')

async function cancel(order) {
  error.value = ''
  try {
    await api('DELETE', `/orders/${order.id}`)
    emit('changed')
  } catch (e) {
    error.value = e.message
  }
}
</script>

<template>
  <section class="panel">
    <h2>My orders</h2>
    <p v-if="error" class="error">{{ error }}</p>
    <div class="scroll">
      <table>
        <thead>
          <tr>
            <th>Time</th><th>Symbol</th><th>Side</th><th>Type</th><th>Price</th><th>Filled</th><th>Status</th><th></th>
          </tr>
        </thead>
        <tbody>
          <tr v-for="o in orders" :key="o.id">
            <td class="muted">{{ clock(o.created_at) }}</td>
            <td>{{ o.symbol }}</td>
            <td :class="o.side === 'BUY' ? 'up' : 'down'">{{ o.side }}</td>
            <td>{{ o.type }}</td>
            <td>{{ rupees(o.price_paise) }}</td>
            <td>{{ o.filled_qty }} / {{ o.quantity }}</td>
            <td><span class="status" :class="o.status">{{ o.status.replace('_', ' ') }}</span></td>
            <td><button v-if="isOpen(o)" class="small" @click="cancel(o)">Cancel</button></td>
          </tr>
          <tr v-if="!orders.length">
            <td colspan="8" class="muted">No orders yet</td>
          </tr>
        </tbody>
      </table>
    </div>
  </section>
</template>
