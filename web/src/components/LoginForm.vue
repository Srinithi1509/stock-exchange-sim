<script setup>
// LoginForm.vue — log in, or create an account and then log in.
import { ref } from 'vue'
import { api } from '../api.js'

const emit = defineEmits(['login'])

const mode = ref('login') // 'login' or 'signup'
const name = ref('')
const email = ref('')
const password = ref('')
const error = ref('')
const busy = ref(false)

async function submit() {
  error.value = ''
  busy.value = true
  try {
    if (mode.value === 'signup') {
      await api('POST', '/auth/signup', { name: name.value, email: email.value, password: password.value })
    }
    const res = await api('POST', '/auth/login', { email: email.value, password: password.value })
    emit('login', res.token)
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

function toggleMode() {
  mode.value = mode.value === 'login' ? 'signup' : 'login'
  error.value = ''
}
</script>

<template>
  <div class="login-page">
    <form class="panel login" @submit.prevent="submit">
      <h1>Stock Exchange Simulator</h1>
      <p class="muted">Paper trading with virtual money.</p>
      <input v-if="mode === 'signup'" v-model="name" placeholder="Name" required />
      <input v-model="email" type="email" placeholder="Email" autocomplete="username" required />
      <input
        v-model="password"
        type="password"
        placeholder="Password (at least 8 characters)"
        autocomplete="current-password"
        required
      />
      <button class="primary" :disabled="busy">{{ mode === 'login' ? 'Log in' : 'Create account' }}</button>
      <p v-if="error" class="error">{{ error }}</p>
      <a href="#" @click.prevent="toggleMode">
        {{ mode === 'login' ? 'New here? Create an account' : 'Already have an account? Log in' }}
      </a>
    </form>
  </div>
</template>
