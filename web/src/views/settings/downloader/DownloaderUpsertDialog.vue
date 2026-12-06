<script setup lang="ts">
import { ref, inject, computed, watch, onBeforeUnmount } from 'vue'
import { useMutation, useQueryClient } from '@tanstack/vue-query'
import { ArrowRight, Check, Eye, EyeOff, Plus, X } from 'lucide-vue-next'
import {
  downloadersCreateMutation,
  downloadersUpdateMutation,
  downloadersTestConfigMutation,
  downloadersListQueryKey,
  downloadersPathCheckMutation,
  downloadersPathChecksQueryKey,
} from '@/client/@tanstack/vue-query.gen'
import type { DownloaderResponse, DownloaderWriteBody, PathCheck } from '@/client/types.gen'
import { problemMessage } from '@/lib/api'
import BaseDialog from '@/components/modals/BaseDialog.vue'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { useModal } from '@/composables/useModal'
import PathCheckResult from './PathCheckResult.vue'

interface Props {
  downloader?: DownloaderResponse | null
}

const props = defineProps<Props>()

const dialogRef = inject('dialogRef') as { value: { close: (data?: unknown) => void } }
const modal = useModal()
const queryClient = useQueryClient()

interface MappingRow {
  downloaderPath: string
  arrflixPath: string
}

// Form state
const downloaderForm = ref({
  name: '',
  type: 'qbittorrent',
  protocol: 'torrent' as 'torrent' | 'usenet',
  url: '',
  username: '',
  password: '',
  configJson: {} as Record<string, unknown>,
  enabled: true,
  default: false,
})
const mappings = ref<MappingRow[]>([])

const downloaderError = ref<string | null>(null)
const showPassword = ref(false)

const displayName = computed(() => downloaderForm.value.name.trim() || 'this downloader')

function filledMappings() {
  return mappings.value
    .map((m) => ({ downloaderPath: m.downloaderPath.trim(), arrflixPath: m.arrflixPath.trim() }))
    .filter((m) => m.downloaderPath !== '' && m.arrflixPath !== '')
}

// --- Path check ---------------------------------------------------------
// The check runs when an existing downloader opens, after a successful
// connection test, shortly after the mappings change, and again on save.
// Only the newest answer is shown, since an earlier request can finish last.
const pathCheck = ref<PathCheck | null>(null)
let checkSeq = 0
const pathCheckMutation = useMutation(downloadersPathCheckMutation())
const checking = computed(() => pathCheckMutation.isPending.value)

async function runPathCheck(): Promise<PathCheck | null> {
  if (!downloaderForm.value.url) return null
  const seq = ++checkSeq
  try {
    const result = await pathCheckMutation.mutateAsync({
      body: {
        ...(props.downloader?.id ? { id: props.downloader.id } : {}),
        type: downloaderForm.value.type,
        url: downloaderForm.value.url,
        username: downloaderForm.value.username || undefined,
        password: downloaderForm.value.password || undefined,
        configJson: downloaderForm.value.configJson,
        pathMappings: filledMappings(),
      },
    })
    if (seq === checkSeq) pathCheck.value = result
    return result
  } catch (err) {
    if (seq === checkSeq) {
      pathCheck.value = {
        status: 'unavailable',
        message: problemMessage(err, "the check didn't run"),
        found: [],
        mappings: [],
        libraries: [],
      }
    }
    return null
  }
}

let checkTimer: ReturnType<typeof setTimeout> | undefined
watch(
  mappings,
  () => {
    clearTimeout(checkTimer)
    if (!pathCheck.value && !checking.value) return
    checkTimer = setTimeout(runPathCheck, 600)
  },
  { deep: true },
)
onBeforeUnmount(() => clearTimeout(checkTimer))

/** Whether the Arrflix path of a row is reported missing by the last check. */
function arrflixPathMissing(row: MappingRow): boolean {
  const path = row.arrflixPath.trim()
  if (!path) return false
  return (
    pathCheck.value?.mappings?.some((m) => m.arrflixPath === path && !m.arrflixPathExists) ?? false
  )
}

// --- Save ---------------------------------------------------------------
const onSaveSuccess = () => {
  queryClient.invalidateQueries({ queryKey: downloadersListQueryKey() })
  queryClient.invalidateQueries({ queryKey: downloadersPathChecksQueryKey() })
  downloaderError.value = null
  dialogRef.value.close({ saved: true })
}
const onSaveError = (err: unknown) => {
  downloaderError.value = problemMessage(err, 'Failed to save downloader')
}

const createDownloaderMutation = useMutation({
  ...downloadersCreateMutation(),
  onSuccess: onSaveSuccess,
  onError: onSaveError,
})
const updateDownloaderMutation = useMutation({
  ...downloadersUpdateMutation(),
  onSuccess: onSaveSuccess,
  onError: onSaveError,
})
const testDownloaderMutation = useMutation({
  ...downloadersTestConfigMutation(),
  onSuccess: async (result) => {
    if (result.success) {
      downloaderError.value = null
      runPathCheck()
      await modal.alert({
        title: 'Connection Test Successful',
        message:
          result.message || `Connection test passed. Version: ${result.version || 'unknown'}`,
        severity: 'success',
      })
    } else {
      downloaderError.value = result.error || 'Connection test failed'
    }
  },
  onError: (err) => {
    downloaderError.value = problemMessage(err, 'Connection test failed')
  },
})

// Initialize form when downloader changes
watch(
  () => props.downloader,
  (downloader) => {
    if (downloader) {
      downloaderForm.value = {
        name: downloader.name || '',
        type: downloader.type || 'qbittorrent',
        protocol: (downloader.protocol as 'torrent' | 'usenet') || 'torrent',
        url: downloader.url || '',
        username: downloader.username || '',
        password: '', // Don't populate password for security
        configJson:
          (downloader.configJson as unknown as Record<string, unknown>) ||
          ({} as Record<string, unknown>),
        enabled: downloader.enabled ?? true,
        default: downloader.default || false,
      }
      mappings.value = (downloader.pathMappings ?? []).map((m) => ({ ...m }))
      runPathCheck()
    } else {
      downloaderForm.value = {
        name: '',
        type: 'qbittorrent',
        protocol: 'torrent',
        url: '',
        username: '',
        password: '',
        configJson: {} as Record<string, unknown>,
        enabled: true,
        default: false,
      }
      mappings.value = []
    }
    downloaderError.value = null
  },
  { immediate: true },
)

const handleSaveDownloader = async () => {
  if (!downloaderForm.value.name || !downloaderForm.value.url) {
    downloaderError.value = 'Name and URL are required'
    return
  }
  const incomplete = mappings.value.some(
    (m) => (m.downloaderPath.trim() === '') !== (m.arrflixPath.trim() === ''),
  )
  if (incomplete) {
    downloaderError.value = 'Each path mapping needs both paths, or remove it'
    return
  }

  const check = await runPathCheck()
  if (check?.status === 'not_visible') {
    const confirmed = await modal.confirm({
      title: `Arrflix can't see ${displayName.value}'s downloads`,
      message: `Imports from ${displayName.value} will fail until Arrflix can see its downloads. Save anyway?`,
      confirmLabel: 'Save anyway',
      cancelLabel: 'Keep editing',
      severity: 'warning',
    })
    if (!confirmed) return
  }

  const body: DownloaderWriteBody = {
    name: downloaderForm.value.name,
    type: downloaderForm.value.type,
    protocol: downloaderForm.value.protocol,
    url: downloaderForm.value.url,
    username: downloaderForm.value.username || '',
    configJson: downloaderForm.value.configJson,
    enabled: downloaderForm.value.enabled,
    default: downloaderForm.value.default,
    pathMappings: filledMappings(),
  }

  if (downloaderForm.value.password !== '') {
    body.password = downloaderForm.value.password
  }

  if (props.downloader?.id) {
    updateDownloaderMutation.mutate({ path: { id: props.downloader.id }, body })
  } else {
    createDownloaderMutation.mutate({ body })
  }
}

const handleTestDownloader = () => {
  if (!downloaderForm.value.url) {
    downloaderError.value = 'URL is required to test connection'
    return
  }
  downloaderError.value = null
  testDownloaderMutation.mutate({
    body: {
      type: downloaderForm.value.type,
      url: downloaderForm.value.url,
      username: downloaderForm.value.username || undefined,
      password: downloaderForm.value.password || undefined,
      configJson: downloaderForm.value.configJson,
    },
  })
}

const handleCancel = () => {
  dialogRef.value.close()
}

const isLoading = computed(
  () =>
    createDownloaderMutation.isPending.value ||
    updateDownloaderMutation.isPending.value ||
    checking.value,
)

const typeOptions = [{ label: 'qBittorrent', value: 'qbittorrent' }]

const protocolOptions = [
  { label: 'Torrent', value: 'torrent' },
  { label: 'Usenet', value: 'usenet' },
]
</script>

<template>
  <BaseDialog :title="downloader ? 'Edit Downloader' : 'Add Downloader'">
    <div class="flex flex-col gap-4">
      <div
        v-if="downloaderError"
        class="p-4 bg-destructive/10 border border-destructive/30 rounded-lg text-destructive text-sm"
      >
        {{ downloaderError }}
      </div>

      <div class="flex flex-col gap-2">
        <Label for="downloader-name">Name</Label>
        <Input id="downloader-name" v-model="downloaderForm.name" placeholder="Downloader name" />
      </div>

      <div class="flex flex-col gap-2">
        <Label for="downloader-type">Type</Label>
        <Select v-model="downloaderForm.type" disabled>
          <SelectTrigger id="downloader-type" class="w-full">
            <SelectValue placeholder="Select type" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem v-for="option in typeOptions" :key="option.value" :value="option.value">
              {{ option.label }}
            </SelectItem>
          </SelectContent>
        </Select>
      </div>

      <div class="flex flex-col gap-2">
        <Label for="downloader-protocol">Protocol</Label>
        <Select v-model="downloaderForm.protocol" disabled>
          <SelectTrigger id="downloader-protocol" class="w-full">
            <SelectValue placeholder="Select protocol" />
          </SelectTrigger>
          <SelectContent>
            <SelectItem v-for="option in protocolOptions" :key="option.value" :value="option.value">
              {{ option.label }}
            </SelectItem>
          </SelectContent>
        </Select>
      </div>

      <div class="flex flex-col gap-2">
        <Label for="downloader-url">URL</Label>
        <Input
          id="downloader-url"
          v-model="downloaderForm.url"
          placeholder="http://localhost:8080"
        />
      </div>

      <div class="flex flex-col gap-2">
        <Label for="downloader-username">Username (optional)</Label>
        <Input id="downloader-username" v-model="downloaderForm.username" />
      </div>

      <div class="flex flex-col gap-2">
        <Label for="downloader-password">Password (optional)</Label>
        <div class="relative">
          <Input
            id="downloader-password"
            v-model="downloaderForm.password"
            :type="showPassword ? 'text' : 'password'"
            :placeholder="downloader ? 'Leave blank to keep current' : ''"
          />
          <Button
            type="button"
            variant="ghost"
            size="icon-sm"
            class="absolute right-1 top-1/2 -translate-y-1/2"
            @click="showPassword = !showPassword"
          >
            <Eye v-if="!showPassword" class="size-4" />
            <EyeOff v-else class="size-4" />
          </Button>
        </div>
      </div>

      <div class="flex items-center justify-between">
        <Label for="downloader-enabled">Enabled</Label>
        <Switch id="downloader-enabled" v-model="downloaderForm.enabled" />
      </div>

      <div class="flex items-center justify-between">
        <Label for="downloader-default">Default</Label>
        <Switch id="downloader-default" v-model="downloaderForm.default" />
      </div>

      <section class="flex flex-col gap-3 border-t pt-4" aria-labelledby="path-mappings-heading">
        <div>
          <h3 id="path-mappings-heading" class="font-medium">Path mappings</h3>
          <p class="text-sm text-muted-foreground">
            Arrflix imports finished downloads from wherever {{ displayName }} says they are. If
            {{ displayName }} runs in another container that mounts your storage under a different
            folder name, tell Arrflix where that folder is on its side. Not needed when both see the
            same paths.
          </p>
        </div>

        <div
          v-if="mappings.length"
          class="-mb-1 hidden gap-2 text-xs text-muted-foreground sm:flex"
        >
          <span class="flex-1">Path in {{ displayName }}</span>
          <span class="w-4" />
          <span class="flex-1">Same folder in Arrflix</span>
          <span class="w-8" />
        </div>
        <ul v-if="mappings.length" class="flex flex-col gap-3">
          <li
            v-for="(row, i) in mappings"
            :key="i"
            class="flex flex-col gap-1"
            data-testid="path-mapping-row"
          >
            <div class="flex items-center justify-between sm:hidden">
              <span class="text-xs text-muted-foreground">Mapping {{ i + 1 }}</span>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                :aria-label="`Remove mapping ${i + 1}`"
                @click="mappings.splice(i, 1)"
              >
                <X class="size-4" />
              </Button>
            </div>
            <div class="flex flex-col gap-2 sm:flex-row sm:items-center">
              <label class="flex flex-1 flex-col gap-1">
                <span class="text-xs text-muted-foreground sm:hidden"
                  >Path in {{ displayName }}</span
                >
                <Input
                  v-model="row.downloaderPath"
                  :aria-label="`Path in ${displayName}, mapping ${i + 1}`"
                  placeholder="/downloads"
                  class="font-mono"
                />
              </label>
              <ArrowRight class="hidden size-4 shrink-0 text-muted-foreground sm:block" />
              <label class="flex flex-1 flex-col gap-1">
                <span class="text-xs text-muted-foreground sm:hidden">Same folder in Arrflix</span>
                <Input
                  v-model="row.arrflixPath"
                  :aria-label="`Path in Arrflix, mapping ${i + 1}`"
                  placeholder="/data/torrents"
                  class="font-mono"
                />
              </label>
              <Button
                type="button"
                variant="ghost"
                size="icon-sm"
                class="hidden sm:inline-flex"
                :aria-label="`Remove mapping ${i + 1}`"
                @click="mappings.splice(i, 1)"
              >
                <X class="size-4" />
              </Button>
            </div>
            <p v-if="arrflixPathMissing(row)" class="text-sm text-destructive">
              Arrflix can't see a folder at {{ row.arrflixPath.trim() }}.
            </p>
          </li>
        </ul>

        <Button
          type="button"
          variant="outline"
          size="sm"
          class="self-start"
          @click="mappings.push({ downloaderPath: '', arrflixPath: '' })"
        >
          <Plus class="mr-2 size-4" />
          Add mapping
        </Button>

        <PathCheckResult :check="pathCheck" :checking="checking" :downloader-name="displayName" />
      </section>
    </div>

    <template #footer>
      <div class="flex w-full flex-wrap items-center justify-between gap-2">
        <Button
          variant="outline"
          :disabled="testDownloaderMutation.isPending.value"
          @click="handleTestDownloader"
        >
          <Check class="mr-2 size-4" />
          Test Connection
        </Button>
        <div class="ml-auto flex gap-2">
          <Button variant="outline" @click="handleCancel">Cancel</Button>
          <Button :disabled="isLoading" @click="handleSaveDownloader">Save</Button>
        </div>
      </div>
    </template>
  </BaseDialog>
</template>
