<script setup lang="ts">
import { computed, ref } from 'vue'
import { useQuery, useMutation, useQueryClient } from '@tanstack/vue-query'
import { Plus, HardDrive } from 'lucide-vue-next'
import {
  downloadersListOptions,
  downloadersListQueryKey,
  downloadersDeleteMutation,
  downloadersTestMutation,
  downloadersPathChecksOptions,
  downloadersPathChecksQueryKey,
} from '@/client/@tanstack/vue-query.gen'
import { type DownloaderResponse } from '@/client/types.gen'
import DataTable from '@/components/tables/DataTable.vue'
import {
  downloaderColumns,
  createDownloaderActions,
  type DownloaderRow,
} from '@/components/tables/configs/downloaderTableConfig'
import { useModal } from '@/composables/useModal'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Skeleton } from '@/components/ui/skeleton'
import DownloaderUpsertDialog from './DownloaderUpsertDialog.vue'
import { problemMessage } from '@/lib/api'
import { pathCheckSummary } from './pathCheckText'

// Data queries
const { data: downloaders, isLoading } = useQuery(downloadersListOptions())
const queryClient = useQueryClient()
const modal = useModal()

function invalidateDownloaders() {
  queryClient.invalidateQueries({ queryKey: downloadersListQueryKey() })
}

// A Test is a login attempt, so it can change the downloader's connection
// state that the row and the path checks report.
function invalidateConnectionState() {
  invalidateDownloaders()
  queryClient.invalidateQueries({ queryKey: downloadersPathChecksQueryKey() })
}

// Error state for table-level errors
const downloaderError = ref<string | null>(null)

// Each downloader's path check. Rows flag the downloaders whose downloads
// Arrflix can't see; the dialog shows the full result.
const pathChecks = useQuery(downloadersPathChecksOptions())
const rows = computed<DownloaderRow[]>(() =>
  (downloaders.value ?? []).map((d) => {
    const check = pathChecks.data.value?.find((c) => c.downloaderId === d.id)?.check
    if (check?.status !== 'not_visible') return d
    const summary = pathCheckSummary(check, d.name)
    return { ...d, pathWarning: [summary.headline + '.', ...summary.details].join(' ') }
  }),
)

// Mutations
const deleteDownloaderMutation = useMutation({
  ...downloadersDeleteMutation(),
  onSuccess: invalidateDownloaders,
  onError: (err) => {
    downloaderError.value = problemMessage(err, 'Failed to delete downloader')
  },
})
const testDownloaderMutation = useMutation({
  ...downloadersTestMutation(),
  onSuccess: async (result) => {
    invalidateConnectionState()
    if (result.success) {
      downloaderError.value = null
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
    invalidateConnectionState()
    downloaderError.value = problemMessage(err, 'Connection test failed')
  },
})

// Handlers
const handleAddDownloader = () => {
  modal.open(DownloaderUpsertDialog, {
    props: {
      class: 'max-w-[90vw] sm:max-w-lg lg:max-w-2xl',
      downloader: null,
    },
  })
}

const handleEditDownloader = (downloader: DownloaderRow) => {
  modal.open(DownloaderUpsertDialog, {
    props: {
      class: 'max-w-[90vw] sm:max-w-lg lg:max-w-2xl',
      downloader,
    },
  })
}

const handleDeleteDownloader = async (downloader: DownloaderResponse) => {
  if (!downloader.id) return
  const confirmed = await modal.confirm({
    title: 'Delete Downloader',
    message: `Are you sure you want to delete "${downloader.name}"?`,
    severity: 'danger',
  })
  if (!confirmed) return
  deleteDownloaderMutation.mutate({ path: { id: downloader.id } })
}

const handleTestDownloader = (downloader: DownloaderResponse) => {
  if (!downloader.id) return
  testDownloaderMutation.mutate({ path: { id: downloader.id } })
}

const downloaderActions = createDownloaderActions(
  handleTestDownloader,
  handleEditDownloader,
  handleDeleteDownloader,
)
</script>

<template>
  <div class="flex flex-col gap-6">
    <Card>
      <CardHeader>
        <div class="flex items-center justify-between">
          <div>
            <CardTitle class="text-xl font-semibold mb-2">Downloaders</CardTitle>
            <p class="text-sm text-muted-foreground">
              Configure download clients for managing torrents and usenet downloads.
            </p>
          </div>
          <Button @click="handleAddDownloader">
            <Plus class="mr-2 size-4" />
            Add Downloader
          </Button>
        </div>
      </CardHeader>
      <CardContent>
        <div
          v-if="downloaderError"
          class="p-4 bg-destructive/10 border border-destructive/30 rounded-lg text-destructive mb-4"
        >
          {{ downloaderError }}
        </div>
        <div v-if="isLoading" class="space-y-3">
          <Skeleton class="h-12 w-full" />
          <Skeleton class="h-12 w-full" />
          <Skeleton class="h-12 w-full" />
        </div>
        <DataTable
          v-else
          :data="rows"
          :columns="downloaderColumns"
          :actions="downloaderActions"
          :loading="isLoading"
          empty-message="No downloaders configured"
          searchable
          search-placeholder="Search downloaders..."
          paginator
          :rows="10"
        >
          <template #empty-icon>
            <HardDrive class="size-5" />
          </template>
        </DataTable>
      </CardContent>
    </Card>
  </div>
</template>
