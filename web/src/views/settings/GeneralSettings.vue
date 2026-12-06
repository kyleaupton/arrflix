<script setup lang="ts">
import { ref, computed, onMounted, watch } from 'vue'
import { useQueryClient } from '@tanstack/vue-query'
import { toast } from 'vue-sonner'
import { settingsList, settingsPatch } from '@/client/sdk.gen'
import { settingsListQueryKey } from '@/client/@tanstack/vue-query.gen'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import VersionCard from '@/components/settings/VersionCard.vue'
import { problemMessage } from '@/lib/api'

type SettingsMap = Record<string, unknown>

const isLoading = ref(true)
const error = ref<string | null>(null)
const settings = ref<SettingsMap>({})
const isSaving = ref(false)

// TMDB key edit state
const tmdbKeyInput = ref('')
const tmdbEditing = ref(false)
const tmdbSaving = ref(false)
const tmdbError = ref<string | null>(null)

async function loadSettings() {
  isLoading.value = true
  error.value = null
  try {
    const res = await settingsList<true>({ throwOnError: true })
    settings.value = res.data as SettingsMap
    siteTitleInput.value = String(settings.value['site.title'] ?? '')
    siteBaseUrlInput.value = String(settings.value['site.base_url'] ?? '')
  } catch {
    error.value = 'Failed to load settings'
  } finally {
    isLoading.value = false
  }
}

async function saveSetting(key: string, value: unknown) {
  isSaving.value = true
  try {
    await settingsPatch<true>({ throwOnError: true, body: { key, value } })
    // Optimistically update local state
    settings.value = { ...settings.value, [key]: value }
  } finally {
    isSaving.value = false
  }
}

onMounted(loadSettings)

const siteTitleInput = ref('')

let siteTitleTimer: ReturnType<typeof setTimeout>
watch(siteTitleInput, (v) => {
  clearTimeout(siteTitleTimer)
  siteTitleTimer = setTimeout(() => saveSetting('site.title', v), 500)
})

const siteBaseUrlInput = ref('')

// Trailing slashes are stripped so the backend can concatenate paths
// (e.g. "<base>/accept?token=…") without producing a double slash.
let siteBaseUrlTimer: ReturnType<typeof setTimeout>
watch(siteBaseUrlInput, (v) => {
  clearTimeout(siteBaseUrlTimer)
  siteBaseUrlTimer = setTimeout(
    () => saveSetting('site.base_url', v.trim().replace(/\/+$/, '')),
    500,
  )
})

const tmdbKeyDisplay = computed(() => {
  const val = settings.value['tmdb.api_key']
  if (typeof val === 'string' && val !== '') return val
  return ''
})

function startTmdbEdit() {
  tmdbKeyInput.value = ''
  tmdbEditing.value = true
  tmdbError.value = null
}

function cancelTmdbEdit() {
  tmdbEditing.value = false
  tmdbKeyInput.value = ''
  tmdbError.value = null
}

async function saveTmdbKey() {
  if (!tmdbKeyInput.value) return
  tmdbSaving.value = true
  tmdbError.value = null
  try {
    await settingsPatch<true>({
      throwOnError: true,
      body: { key: 'tmdb.api_key', value: tmdbKeyInput.value },
    })
    settings.value = { ...settings.value, 'tmdb.api_key': '********' }
    tmdbEditing.value = false
    tmdbKeyInput.value = ''
  } catch (err) {
    tmdbError.value = problemMessage(err, 'Failed to save TMDB key')
  } finally {
    tmdbSaving.value = false
  }
}

const queryClient = useQueryClient()

const apiTokensEnabled = computed(() => settings.value['auth.api_tokens_enabled'] !== false)

async function setApiTokensEnabled(on: boolean) {
  try {
    await saveSetting('auth.api_tokens_enabled', on)
    // The Access tokens page reads this setting through the settings query.
    void queryClient.invalidateQueries({ queryKey: settingsListQueryKey() })
  } catch (err) {
    toast.error(problemMessage(err, 'Failed to save API access'))
  }
}

// const maxPerUser = computed({
//   get: () => Number(settings.value['requests.max_per_user'] ?? 0),
//   set: (v: number) => saveSetting('requests.max_per_user', v),
// })
</script>

<template>
  <div class="flex flex-col gap-6">
    <div>
      <h1 class="text-2xl font-semibold">General Settings</h1>
    </div>
    <div
      v-if="error"
      class="p-4 bg-destructive/10 border border-destructive/30 rounded-lg text-destructive"
    >
      {{ error }}
    </div>
    <div v-if="isLoading" class="space-y-3">
      <Skeleton class="h-24 w-full" />
      <Skeleton class="h-24 w-full" />
      <Skeleton class="h-24 w-full" />
    </div>
    <div v-else class="grid gap-4 md:grid-cols-2">
      <VersionCard />

      <Card>
        <CardHeader>
          <div class="flex items-center justify-between">
            <CardTitle>Site</CardTitle>
            <span v-if="isSaving" class="text-xs text-muted-foreground">Saving…</span>
          </div>
        </CardHeader>
        <CardContent class="flex flex-col gap-4">
          <div class="flex flex-col gap-2">
            <Label for="site-title" class="text-sm text-muted-foreground">Site title</Label>
            <Input id="site-title" v-model="siteTitleInput" />
          </div>
          <div class="flex flex-col gap-2">
            <Label for="site-base-url" class="text-sm text-muted-foreground">Base URL</Label>
            <Input
              id="site-base-url"
              v-model="siteBaseUrlInput"
              type="url"
              inputmode="url"
              placeholder="https://arrflix.example"
            />
            <p class="text-xs text-muted-foreground">
              The public URL Arrflix is reached at. Used to build links in outbound email such as
              invitations. When empty, invite emails fall back to the request origin and, failing
              that, aren't sent (the copyable link still works).
            </p>
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>API access</CardTitle>
        </CardHeader>
        <CardContent>
          <div class="flex items-center justify-between gap-4">
            <div class="flex flex-col gap-0.5">
              <Label for="api-access" class="text-sm font-medium">API access</Label>
              <span id="api-access-help" class="text-xs text-muted-foreground">
                Let people use access tokens for scripts and AI agents (MCP). Turning this off stops
                every token at once.
              </span>
            </div>
            <Switch
              id="api-access"
              aria-describedby="api-access-help"
              :model-value="apiTokensEnabled"
              :disabled="isSaving"
              @update:model-value="(v: boolean) => setApiTokensEnabled(v)"
            />
          </div>
        </CardContent>
      </Card>

      <Card>
        <CardHeader>
          <CardTitle>Integrations</CardTitle>
        </CardHeader>
        <CardContent class="grid gap-0">
          <!-- TMDB -->
          <div class="py-3 first:pt-0 last:pb-0 border-b last:border-b-0">
            <div class="flex items-center justify-between">
              <div class="flex flex-col gap-0.5">
                <span class="text-sm font-medium">TMDB</span>
                <span class="text-xs text-muted-foreground">Media metadata provider</span>
              </div>
              <div class="flex items-center gap-3">
                <span
                  class="flex items-center gap-1.5 text-xs"
                  :class="tmdbKeyDisplay ? 'text-emerald-500' : 'text-muted-foreground'"
                >
                  <span
                    class="size-1.5 rounded-full"
                    :class="tmdbKeyDisplay ? 'bg-emerald-500' : 'bg-muted-foreground'"
                  />
                  {{ tmdbKeyDisplay ? 'Connected' : 'Not configured' }}
                </span>
                <Button v-if="!tmdbEditing" size="sm" variant="outline" @click="startTmdbEdit">
                  {{ tmdbKeyDisplay ? 'Change' : 'Configure' }}
                </Button>
              </div>
            </div>
            <!-- Inline edit -->
            <div v-if="tmdbEditing" class="mt-3 flex flex-col gap-2">
              <div v-if="tmdbError" class="text-sm text-destructive">{{ tmdbError }}</div>
              <div class="flex items-center gap-2">
                <Input
                  id="tmdb-key"
                  v-model="tmdbKeyInput"
                  type="password"
                  placeholder="Enter TMDB API key"
                  class="flex-1"
                  :disabled="tmdbSaving"
                />
                <Button size="sm" :disabled="tmdbSaving || !tmdbKeyInput" @click="saveTmdbKey">
                  {{ tmdbSaving ? 'Validating...' : 'Save' }}
                </Button>
                <Button size="sm" variant="outline" :disabled="tmdbSaving" @click="cancelTmdbEdit">
                  Cancel
                </Button>
              </div>
            </div>
          </div>

          <!-- OpenSubtitles (placeholder) -->
          <div class="py-3 first:pt-0 last:pb-0 border-b last:border-b-0">
            <div class="flex items-center justify-between">
              <div class="flex flex-col gap-0.5">
                <span class="text-sm font-medium">OpenSubtitles</span>
                <span class="text-xs text-muted-foreground">Automatic subtitle downloads</span>
              </div>
              <div class="flex items-center gap-3">
                <span class="flex items-center gap-1.5 text-xs text-muted-foreground">
                  <span class="size-1.5 rounded-full bg-muted-foreground" />
                  Not configured
                </span>
                <Button size="sm" variant="outline" disabled> Configure </Button>
              </div>
            </div>
          </div>
        </CardContent>
      </Card>
    </div>
  </div>
</template>
