<script setup lang="ts">
import { computed, ref } from 'vue'
import { useMutation, useQuery, useQueryClient } from '@tanstack/vue-query'
import { toast } from 'vue-sonner'
import { Check, Copy, KeyRound, Pencil, Plus, Trash2 } from 'lucide-vue-next'
import {
  apiTokensCreateMutation,
  apiTokensListOptions,
  apiTokensListQueryKey,
  apiTokensRenameMutation,
  apiTokensRevokeAllMutation,
  apiTokensRevokeMutation,
  settingsListOptions,
} from '@/client/@tanstack/vue-query.gen'
import type { ApiToken, ApiTokenCreated, ApiTokensCreateInputBody } from '@/client/types.gen'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Skeleton } from '@/components/ui/skeleton'
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from '@/components/ui/dialog'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { useModal } from '@/composables/useModal'
import { problemMessage } from '@/lib/api'
import { useAuthStore } from '@/stores/auth'

type Preset = ApiTokensCreateInputBody['preset']
type Expiry = NonNullable<ApiTokensCreateInputBody['expiresIn']>

const NAME_MAX = 64

const PRESETS: { value: Preset; label: string; description: string }[] = [
  { value: 'read_only', label: 'Read-only', description: 'Can see everything, change nothing.' },
  {
    value: 'rules',
    label: 'Rules',
    description: 'Can see everything, and change quality, routing and naming rules.',
  },
  {
    value: 'full',
    label: 'Full',
    description: 'Can do everything you can, except manage tokens and passwords.',
  },
]

const EXPIRIES: { value: Expiry; label: string }[] = [
  { value: '30d', label: '30 days' },
  { value: '90d', label: '90 days' },
  { value: '1y', label: '1 year' },
  { value: 'never', label: 'Never' },
]

const auth = useAuthStore()
const queryClient = useQueryClient()
const modal = useModal()

const tokensQuery = useQuery(apiTokensListOptions())
const tokens = computed(() => tokensQuery.data.value ?? [])
const activeCount = computed(() => tokens.value.filter((t) => t.status === 'active').length)
const listError = computed(() =>
  problemMessage(tokensQuery.error.value, "Couldn't load your access tokens."),
)

// The setting lives in the admin settings list. A viewer who can't read it is
// treated as having API access on; the server still refuses a create when off.
const settingsQuery = useQuery(
  computed(() => ({
    ...settingsListOptions(),
    enabled: auth.can('admin.settings.read'),
  })),
)
const apiAccessOn = computed(() => settingsQuery.data.value?.['auth.api_tokens_enabled'] !== false)

function invalidateTokens() {
  return queryClient.invalidateQueries({ queryKey: apiTokensListQueryKey() })
}

function presetLabel(preset: Preset): string {
  return PRESETS.find((p) => p.value === preset)?.label ?? preset
}

function presetDescription(preset: Preset): string {
  return PRESETS.find((p) => p.value === preset)?.description ?? ''
}

function formatDate(value: string | null): string {
  return value ? new Date(value).toLocaleDateString() : 'Never'
}

// --- Create ---------------------------------------------------------------

const createOpen = ref(false)
const createName = ref('')
const createPreset = ref<Preset>('read_only')
const createExpiry = ref<Expiry>('never')
const createError = ref<string | null>(null)
// The full token exists only here, between a successful create and the dialog
// closing; it is never fetched again.
const created = ref<ApiTokenCreated | null>(null)
const copied = ref(false)

function openCreate() {
  createName.value = ''
  createPreset.value = 'read_only'
  createExpiry.value = 'never'
  createError.value = null
  created.value = null
  copied.value = false
  createOpen.value = true
}

function setCreateOpen(open: boolean) {
  createOpen.value = open
  if (!open) {
    created.value = null
    copied.value = false
  }
}

const createToken = useMutation({
  ...apiTokensCreateMutation(),
  onSuccess: (token) => {
    created.value = token
    void invalidateTokens()
  },
  onError: (err) => {
    createError.value = problemMessage(err, 'Could not create the token')
  },
})

function submitCreate() {
  const name = createName.value.trim()
  if (!name) {
    createError.value = 'Name is required'
    return
  }
  if (name.length > NAME_MAX) {
    createError.value = `Name must be at most ${NAME_MAX} characters`
    return
  }
  createError.value = null
  createToken.mutate({
    body: { name, preset: createPreset.value, expiresIn: createExpiry.value },
  })
}

async function copyToken() {
  if (!created.value) return
  try {
    await navigator.clipboard.writeText(created.value.token)
    copied.value = true
    setTimeout(() => (copied.value = false), 2000)
  } catch {
    // Clipboard blocked (insecure context / permissions); the field is
    // selectable, so the token can still be copied by hand.
  }
}

// --- Rename ---------------------------------------------------------------

const editingId = ref<string | null>(null)
const editName = ref('')

function startRename(token: ApiToken) {
  editingId.value = token.id
  editName.value = token.name
}

function cancelRename() {
  editingId.value = null
}

const renameToken = useMutation({
  ...apiTokensRenameMutation(),
  onSuccess: () => {
    editingId.value = null
    void invalidateTokens()
  },
  onError: (err) => {
    toast.error(problemMessage(err, 'Could not rename the token'))
  },
})

function saveRename(token: ApiToken) {
  const name = editName.value.trim()
  if (!name || name.length > NAME_MAX) {
    toast.error(name ? `Name must be at most ${NAME_MAX} characters` : 'Name is required')
    return
  }
  if (name === token.name) {
    editingId.value = null
    return
  }
  renameToken.mutate({ path: { id: token.id }, body: { name } })
}

// --- Revoke ---------------------------------------------------------------

const revokeToken = useMutation({
  ...apiTokensRevokeMutation(),
  onSuccess: () => {
    toast.success('Token revoked')
    void invalidateTokens()
  },
  onError: (err) => {
    toast.error(problemMessage(err, 'Could not revoke the token'))
  },
})

const revokeAll = useMutation({
  ...apiTokensRevokeAllMutation(),
  onSuccess: () => {
    toast.success('All tokens revoked')
    void invalidateTokens()
  },
  onError: (err) => {
    toast.error(problemMessage(err, 'Could not revoke your tokens'))
  },
})

async function confirmRevoke(token: ApiToken) {
  const ok = await modal.confirm({
    title: 'Revoke token',
    message: `Revoke "${token.name}"? Anything using it stops working.`,
    confirmLabel: 'Revoke',
    severity: 'danger',
  })
  if (ok) revokeToken.mutate({ path: { id: token.id } })
}

async function confirmRevokeAll() {
  const ok = await modal.confirm({
    title: 'Revoke all tokens',
    message: 'Revoke all of your access tokens? Anything using them stops working.',
    confirmLabel: 'Revoke all',
    severity: 'danger',
  })
  if (ok) revokeAll.mutate({})
}
</script>

<template>
  <div class="mx-auto flex max-w-3xl flex-col gap-6">
    <header class="flex flex-wrap items-start justify-between gap-3">
      <div class="flex flex-col gap-1">
        <h1 class="text-2xl font-semibold">Access tokens</h1>
        <p class="text-muted-foreground">
          Let scripts and AI agents (MCP) act as you with an access token.
        </p>
      </div>
      <div class="flex items-center gap-2">
        <Button
          v-if="activeCount > 0"
          variant="outline"
          size="sm"
          :disabled="revokeAll.isPending.value"
          @click="confirmRevokeAll"
        >
          Revoke all
        </Button>
        <Button size="sm" :disabled="!apiAccessOn" @click="openCreate">
          <Plus class="size-4" />
          Create token
        </Button>
      </div>
    </header>

    <p
      v-if="!apiAccessOn"
      role="status"
      class="rounded-lg border border-amber-500/30 bg-amber-500/10 p-3 text-sm"
    >
      API access is turned off. An admin can turn it on in Settings ▸ General.
    </p>

    <div v-if="tokensQuery.isLoading.value" class="space-y-2">
      <Skeleton class="h-16 w-full rounded-lg" />
      <Skeleton class="h-16 w-full rounded-lg" />
    </div>

    <p v-else-if="tokensQuery.isError.value" class="text-sm text-destructive">{{ listError }}</p>

    <p
      v-else-if="tokens.length === 0"
      class="rounded-lg border border-dashed p-6 text-center text-sm text-muted-foreground"
    >
      You have no access tokens.
    </p>

    <ul v-else class="flex flex-col gap-2" aria-label="Access tokens">
      <li
        v-for="token in tokens"
        :key="token.id"
        class="flex flex-wrap items-center gap-3 rounded-lg border p-3"
        :class="{ 'opacity-60': token.status !== 'active' }"
        :data-status="token.status"
      >
        <KeyRound class="size-5 shrink-0 text-muted-foreground" />

        <div class="min-w-0 flex-1">
          <form
            v-if="editingId === token.id"
            class="flex items-center gap-2"
            @submit.prevent="saveRename(token)"
          >
            <Input
              v-model="editName"
              :aria-label="`New name for ${token.name}`"
              :maxlength="NAME_MAX"
              class="h-8"
              @keydown.esc="cancelRename"
            />
            <Button type="submit" size="sm" :disabled="renameToken.isPending.value">Save</Button>
            <Button type="button" size="sm" variant="ghost" @click="cancelRename">Cancel</Button>
          </form>
          <div v-else class="flex flex-wrap items-center gap-x-2 gap-y-1 text-sm font-medium">
            <span>{{ token.name }}</span>
            <Badge variant="secondary" class="font-normal">{{ presetLabel(token.preset) }}</Badge>
            <Badge v-if="token.status === 'revoked'" variant="outline" class="font-normal">
              Revoked
            </Badge>
            <Badge v-else-if="token.status === 'expired'" variant="outline" class="font-normal">
              Expired
            </Badge>
          </div>
          <p class="mt-1 text-xs text-muted-foreground">
            Created {{ formatDate(token.createdAt) }} · Last used
            {{ formatDate(token.lastUsedAt) }} · Expires {{ formatDate(token.expiresAt) }}
          </p>
        </div>

        <div v-if="token.status === 'active' && editingId !== token.id" class="flex gap-1">
          <Button variant="ghost" size="sm" @click="startRename(token)">
            <Pencil class="size-4" />
            <span class="sr-only">Rename {{ token.name }}</span>
          </Button>
          <Button
            variant="ghost"
            size="sm"
            class="text-muted-foreground hover:text-destructive"
            @click="confirmRevoke(token)"
          >
            <Trash2 class="size-4" />
            <span class="sr-only">Revoke {{ token.name }}</span>
          </Button>
        </div>
      </li>
    </ul>
  </div>

  <Dialog :open="createOpen" @update:open="setCreateOpen">
    <DialogContent class="sm:max-w-md">
      <template v-if="created">
        <DialogHeader>
          <DialogTitle>Token created</DialogTitle>
          <DialogDescription>You won't see this token again.</DialogDescription>
        </DialogHeader>
        <div class="flex items-center gap-2">
          <Input
            :model-value="created.token"
            readonly
            aria-label="Access token"
            class="font-mono text-xs"
            @focus="($event.target as HTMLInputElement).select()"
          />
          <Button variant="outline" size="sm" @click="copyToken">
            <component :is="copied ? Check : Copy" class="size-4" />
            {{ copied ? 'Copied' : 'Copy' }}
          </Button>
        </div>
        <DialogFooter>
          <Button @click="setCreateOpen(false)">Done</Button>
        </DialogFooter>
      </template>

      <form v-else class="flex flex-col gap-4" @submit.prevent="submitCreate">
        <DialogHeader>
          <DialogTitle>Create token</DialogTitle>
          <DialogDescription>
            A token acts as you, limited to what its preset allows.
          </DialogDescription>
        </DialogHeader>

        <div class="flex flex-col gap-2">
          <Label for="token-name">Name</Label>
          <Input
            id="token-name"
            v-model="createName"
            :maxlength="NAME_MAX"
            placeholder="e.g. Claude or Home Assistant"
          />
        </div>

        <div class="grid gap-4 sm:grid-cols-2">
          <div class="flex flex-col gap-2">
            <Label for="token-preset">Preset</Label>
            <Select v-model="createPreset">
              <SelectTrigger
                id="token-preset"
                class="w-full"
                aria-describedby="token-preset-description"
              >
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem v-for="p in PRESETS" :key="p.value" :value="p.value">
                  {{ p.label }}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
          <p
            id="token-preset-description"
            class="-mt-2 text-sm text-muted-foreground sm:order-last sm:col-span-2"
          >
            {{ presetDescription(createPreset) }}
          </p>
          <div class="flex flex-col gap-2">
            <Label for="token-expiry">Expires</Label>
            <Select v-model="createExpiry">
              <SelectTrigger id="token-expiry" class="w-full">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                <SelectItem v-for="e in EXPIRIES" :key="e.value" :value="e.value">
                  {{ e.label }}
                </SelectItem>
              </SelectContent>
            </Select>
          </div>
        </div>

        <p v-if="createError" class="text-sm text-destructive">{{ createError }}</p>

        <DialogFooter class="gap-2">
          <Button type="button" variant="ghost" @click="setCreateOpen(false)">Cancel</Button>
          <Button type="submit" :disabled="createToken.isPending.value">
            {{ createToken.isPending.value ? 'Creating…' : 'Create' }}
          </Button>
        </DialogFooter>
      </form>
    </DialogContent>
  </Dialog>
</template>
