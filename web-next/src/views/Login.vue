<script setup lang="ts">
import { reactive } from 'vue'
import { useRoute, useRouter } from 'vue-router'
import { useAuthStore } from '@/stores/auth'

const router = useRouter()
const route = useRoute()
const auth = useAuthStore()

const state = reactive({ login: '', password: '' })

async function signIn() {
  const ok = await auth.loginWithPassword(state.login, state.password)
  if (!ok) return
  const param = route.query.redirect
  const target = Array.isArray(param) ? param[0] : param
  await router.replace(target?.startsWith('/') ? target : '/')
}
</script>

<template>
  <main class="flex min-h-(--screen) items-center justify-center p-6">
    <UForm :state="state" class="w-full max-w-sm space-y-4" @submit="signIn">
      <h1 class="text-xl font-semibold">Sign in to Arrflix</h1>
      <div v-if="auth.errorMessage" role="alert">
        <UAlert color="error" variant="soft" :title="auth.errorMessage" />
      </div>
      <UFormField label="Email or username" name="login">
        <UInput v-model="state.login" autocomplete="username" required class="w-full" />
      </UFormField>
      <UFormField label="Password" name="password">
        <UInput
          v-model="state.password"
          type="password"
          autocomplete="current-password"
          required
          class="w-full"
        />
      </UFormField>
      <UButton type="submit" label="Sign in" block :loading="auth.isLoading" />
    </UForm>
  </main>
</template>
