<script setup>
// App.vue — the root component: shows the login page or the trading screen.
import { ref } from 'vue'
import { getToken, setToken, whenUnauthorized } from './api.js'
import LoginForm from './components/LoginForm.vue'
import TradingView from './components/TradingView.vue'

const token = ref(getToken())

function login(newToken) {
  setToken(newToken)
  token.value = newToken
}

function logout() {
  setToken(null)
  token.value = null
}

whenUnauthorized(logout) // expired token → back to the login page
</script>

<template>
  <LoginForm v-if="!token" @login="login" />
  <TradingView v-else @logout="logout" />
</template>
