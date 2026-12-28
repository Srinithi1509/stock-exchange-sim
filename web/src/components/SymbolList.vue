<script setup>
// SymbolList.vue — every symbol with its live last price. Click one to select it.
import { rupees } from '../format.js'

defineProps({ symbols: Array, selected: String })
const emit = defineEmits(['select'])
</script>

<template>
  <section class="panel">
    <h2>Symbols</h2>
    <ul class="symbol-list">
      <li
        v-for="s in symbols"
        :key="s.symbol"
        :class="{ active: s.symbol === selected }"
        @click="emit('select', s.symbol)"
      >
        <div>
          <strong>{{ s.symbol }}</strong>
          <small class="muted">{{ s.name }}</small>
        </div>
        <span :class="{ up: s.change > 0, down: s.change < 0 }">
          {{ s.change > 0 ? '▲' : s.change < 0 ? '▼' : '' }} {{ rupees(s.last_price_paise) }}
        </span>
      </li>
    </ul>
  </section>
</template>
