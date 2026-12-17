<script setup lang="ts">
import { ref } from 'vue'
import type { DropdownMenuItem } from '@nuxt/ui'
import ErrorState from '@/components/ErrorState.vue'
import ResponsiveDialog from '@/components/ResponsiveDialog.vue'
import SettingsRow from '@/components/SettingsRow.vue'
import StatusLabel from '@/components/StatusLabel.vue'
import { TITLE_STATUS, type StatusTone } from '@/lib/titleStatus'

const sections = [
  ['text', 'Text'],
  ['status', 'Status'],
  ['buttons', 'Buttons and menus'],
  ['fields', 'Fields'],
  ['settings', 'Settings rows'],
  ['tabs', 'Tabs'],
  ['dialogs', 'Dialogs and sheets'],
  ['messages', 'Messages'],
  ['states', 'Loading, empty, error'],
]

const tones: { tone: StatusTone; name: string; meaning: string }[] = [
  { tone: 'ready', name: 'Ready', meaning: "It's here." },
  { tone: 'working', name: 'Working', meaning: 'In progress. Nothing to do.' },
  { tone: 'stuck', name: 'Stuck', meaning: 'Waiting on a person, or taking too long.' },
  { tone: 'waiting', name: 'Waiting', meaning: "Nothing is happening, and that's fine." },
  { tone: 'failed', name: 'Failed', meaning: 'It gave up.' },
]
const statesOf = (tone: StatusTone) =>
  Object.entries(TITLE_STATUS)
    .filter(([, look]) => look.tone === tone)
    .map(([state]) => state)

const episodes: {
  title: string
  state: string
  tone?: StatusTone
  label?: string
  date: string
}[] = [
  { title: '1. The Keeper', state: 'available', date: 'Nov 15' },
  { title: '2. Salt Line', state: 'available', date: 'Nov 22' },
  {
    title: '3. Undertow',
    state: 'searching',
    tone: 'stuck',
    label: 'No good release yet, searching again tonight',
    date: 'Dec 6',
  },
  {
    title: '4. What the Fog Kept',
    state: 'downloading',
    label: 'Downloading, 1 min left',
    date: 'Dec 13',
  },
  { title: '5. Second Watch', state: 'unreleased', label: 'Airs Dec 20', date: '' },
  { title: '6. The Long Dark', state: 'unavailable', date: 'Dec 27' },
]

const menu: DropdownMenuItem[][] = [
  [
    { label: 'Search now', icon: 'i-lucide-refresh-cw' },
    { label: 'Find another release', icon: 'i-lucide-list' },
    { label: 'Change quality', icon: 'i-lucide-sliders-horizontal', disabled: true },
  ],
  [{ label: 'Remove from library', icon: 'i-lucide-trash-2', color: 'error' }],
]

const qualities = ['HD series', 'Any HD', '4K when available']
const quality = ref('HD series')
const name = ref('Arrflix')
const notes = ref('')
const apiAccess = ref(true)
const autoApprove = ref(false)
const subtitles = ref<boolean | 'indeterminate'>(true)
const extras = ref<boolean | 'indeterminate'>(false)
const tab = ref<string | number>('missing')
const tabs = [
  { label: 'Missing', value: 'missing' },
  { label: 'Downloading', value: 'downloading' },
  { label: 'History', value: 'history' },
]

const retrying = ref(false)
function retry() {
  retrying.value = true
  setTimeout(() => (retrying.value = false), 1200)
}

const toast = useToast()
</script>

<template>
  <div class="min-h-dvh bg-nav lg:flex lg:h-dvh lg:gap-2 lg:p-2">
    <nav
      aria-label="Pieces"
      class="hidden w-56 shrink-0 flex-col gap-0.5 overflow-y-auto px-1 py-3 lg:flex"
    >
      <span class="type-section px-2.5 pb-4">Arrflix</span>
      <a
        v-for="[id, label] in sections"
        :key="id"
        :href="`#${id}`"
        class="rounded-md px-2.5 py-1.5 text-sm font-medium text-toned hover:bg-white/5"
        >{{ label }}</a
      >
    </nav>

    <main
      class="min-w-0 flex-1 bg-default pt-[env(safe-area-inset-top)] pb-[env(safe-area-inset-bottom)] lg:overflow-y-auto lg:rounded-xl lg:ring lg:ring-default"
    >
      <div class="mx-auto flex max-w-3xl flex-col gap-16 px-5 py-10 sm:px-8 sm:py-14">
        <header class="flex flex-col gap-1">
          <h1 class="type-title">Pieces</h1>
          <p class="type-secondary">
            Every basic part of the app on one page. Only in development.
          </p>
        </header>

        <section id="text" class="flex scroll-mt-8 flex-col gap-5">
          <h2 class="type-section">Text</h2>
          <div class="flex flex-col gap-1">
            <span class="type-title">Quality profiles</span>
            <span class="type-secondary">Page title</span>
          </div>
          <div class="flex flex-col gap-1">
            <span class="type-section">Finding releases</span>
            <span class="type-secondary">Section title</span>
          </div>
          <div class="flex flex-col gap-1">
            <p class="max-w-prose">
              When the last staffed lighthouse on a northern coast is scheduled to go dark, its
              keeper finds a logbook entry dated three weeks from now.
            </p>
            <span class="type-secondary">Body</span>
          </div>
          <div class="flex flex-col gap-1">
            <span class="type-secondary"
              >Last searched today at 3:57. 3 of 4 indexers answered.</span
            >
            <span class="type-secondary">Secondary text</span>
          </div>
          <div class="flex flex-col gap-1">
            <span class="type-file"
              >Northlight.S03E04.Undertow.1080p.AMZN.WEB-DL.DDP5.1.H.264-GROUP.mkv</span
            >
            <span class="type-secondary">File name</span>
          </div>
        </section>

        <section id="status" class="flex scroll-mt-8 flex-col gap-6">
          <h2 class="type-section">Status</h2>
          <dl class="flex flex-col gap-6">
            <div
              v-for="{ tone, name: toneName, meaning } in tones"
              :key="tone"
              class="grid gap-x-8 gap-y-2 sm:grid-cols-[16rem_1fr]"
            >
              <dt>
                <span class="block font-medium">{{ toneName }}</span>
                <span class="type-secondary">{{ meaning }}</span>
              </dt>
              <dd class="flex flex-wrap items-start gap-x-6 gap-y-2">
                <StatusLabel v-for="state in statesOf(tone)" :key="state" :state="state" />
              </dd>
            </div>
          </dl>

          <div class="flex flex-col gap-2">
            <h3 class="type-secondary">In a list</h3>
            <ul class="-mx-3">
              <li
                v-for="episode in episodes"
                :key="episode.title"
                class="flex items-center gap-4 rounded-lg px-3 py-2.5 hover:bg-white/3"
              >
                <div class="h-14 w-24 shrink-0 rounded-md bg-white/8 sm:h-16 sm:w-28" />
                <div class="flex min-w-0 flex-1 flex-col">
                  <span class="truncate font-medium">{{ episode.title }}</span>
                  <StatusLabel :state="episode.state" :tone="episode.tone" :label="episode.label" />
                </div>
                <span class="type-secondary hidden shrink-0 sm:block">{{ episode.date }}</span>
              </li>
            </ul>
          </div>
        </section>

        <section id="buttons" class="flex scroll-mt-8 flex-col gap-5">
          <h2 class="type-section">Buttons and menus</h2>
          <div class="flex flex-wrap items-center gap-2">
            <UButton label="Request" />
            <UButton label="Search now" icon="i-lucide-refresh-cw" color="neutral" variant="soft" />
            <UButton label="Cancel" color="neutral" variant="ghost" />
            <UButton label="Remove" color="error" variant="soft" />
            <UTooltip text="Copy link">
              <UButton
                icon="i-lucide-link"
                aria-label="Copy link"
                color="neutral"
                variant="ghost"
              />
            </UTooltip>
            <UDropdownMenu :items="menu">
              <UButton
                icon="i-lucide-ellipsis"
                aria-label="More actions"
                color="neutral"
                variant="soft"
              />
            </UDropdownMenu>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <UButton label="Request" size="xl" />
            <UButton
              label="Search now"
              icon="i-lucide-refresh-cw"
              size="xl"
              color="neutral"
              variant="soft"
            />
            <span class="type-secondary ml-2">Large, for title pages</span>
          </div>
          <div class="flex flex-wrap items-center gap-2">
            <UButton label="Saving" loading />
            <UButton label="Request" disabled />
            <UButton label="Search now" color="neutral" variant="soft" disabled />
            <span class="type-secondary ml-2">Busy and disabled</span>
          </div>
        </section>

        <section id="fields" class="flex scroll-mt-8 flex-col gap-5">
          <h2 class="type-section">Fields</h2>
          <div class="flex max-w-sm flex-col gap-5">
            <UFormField label="Name" help="Shown in the browser tab.">
              <UInput v-model="name" class="w-full" />
            </UFormField>
            <UFormField label="Address" error="Enter a full address, such as https://example.com.">
              <UInput model-value="example" class="w-full" />
            </UFormField>
            <UFormField label="Search">
              <UInput icon="i-lucide-search" placeholder="Movies and series" class="w-full" />
            </UFormField>
            <UFormField label="Quality">
              <USelect v-model="quality" :items="qualities" class="w-full" />
            </UFormField>
            <UFormField label="Note">
              <UTextarea v-model="notes" placeholder="Anything we should know?" class="w-full" />
            </UFormField>
            <div class="flex flex-col gap-2 pointer-coarse:gap-0">
              <UCheckbox v-model="subtitles" label="Download subtitles" />
              <UCheckbox v-model="extras" label="Include extras" />
              <UCheckbox label="Not available here" disabled />
            </div>
            <div class="flex items-center gap-6">
              <USwitch v-model="apiAccess" label="On" />
              <USwitch v-model="autoApprove" label="Off" />
              <USwitch label="Disabled" disabled />
            </div>
          </div>
        </section>

        <section id="settings" class="flex scroll-mt-8 flex-col gap-1">
          <h2 class="type-section">Settings rows</h2>
          <div class="divide-y divide-default">
            <SettingsRow label="Title" description="Shown in the browser tab and in emails.">
              <UInput v-model="name" class="w-full" />
            </SettingsRow>
            <SettingsRow
              label="Default quality"
              description="Used when a request doesn't pick one."
            >
              <USelect v-model="quality" :items="qualities" class="w-full" />
            </SettingsRow>
            <SettingsRow
              label="API access"
              description="Scripts and AI agents can connect with a token. Turning this off stops every token."
              inline
            >
              <USwitch v-model="apiAccess" />
            </SettingsRow>
            <SettingsRow
              label="Approve requests automatically"
              description="New requests start downloading without waiting for you."
              inline
            >
              <USwitch v-model="autoApprove" />
            </SettingsRow>
          </div>
        </section>

        <section id="tabs" class="flex scroll-mt-8 flex-col gap-5">
          <h2 class="type-section">Tabs</h2>
          <UTabs v-model="tab" :items="tabs" :content="false" variant="link" />
          <UTabs
            v-model="tab"
            :items="tabs"
            :content="false"
            color="neutral"
            class="w-fit max-w-full"
          />
        </section>

        <section id="dialogs" class="flex scroll-mt-8 flex-col gap-4">
          <h2 class="type-section">Dialogs and sheets</h2>
          <p class="type-secondary max-w-prose">
            A dialog on desktop and a bottom sheet on a phone.
          </p>
          <div class="flex flex-wrap gap-2">
            <ResponsiveDialog
              title="Request Northlight"
              description="You'll get a notification when it's ready."
            >
              <template #trigger>
                <UButton label="Open dialog" color="neutral" variant="soft" />
              </template>
              <div class="flex flex-col gap-5">
                <UFormField label="Quality">
                  <USelect v-model="quality" :items="qualities" class="w-full" />
                </UFormField>
                <UFormField label="Note">
                  <UInput v-model="notes" placeholder="Anything we should know?" class="w-full" />
                </UFormField>
              </div>
              <template #footer>
                <UButton label="Request" class="justify-center" />
              </template>
            </ResponsiveDialog>
          </div>
        </section>

        <section id="messages" class="flex scroll-mt-8 flex-col gap-4">
          <h2 class="type-section">Messages</h2>
          <div class="flex flex-wrap gap-2">
            <UButton
              label="Show a message"
              color="neutral"
              variant="soft"
              @click="
                toast.add({
                  title: 'Northlight requested',
                  description: 'We’ll let you know when it’s ready.',
                  icon: 'i-lucide-check',
                  color: 'success',
                })
              "
            />
            <UButton
              label="Show an error"
              color="neutral"
              variant="soft"
              @click="
                toast.add({
                  title: 'Couldn’t save the profile',
                  description: 'The server didn’t answer. Try again in a moment.',
                  icon: 'i-lucide-circle-alert',
                  color: 'error',
                })
              "
            />
          </div>
        </section>

        <section id="states" class="flex scroll-mt-8 flex-col gap-8">
          <h2 class="type-section">Loading, empty, error</h2>
          <div role="status" aria-label="Loading" class="flex flex-col gap-5">
            <div v-for="n in 3" :key="n" class="flex items-center gap-4">
              <USkeleton class="h-14 w-24 shrink-0 sm:h-16 sm:w-28" />
              <div class="flex flex-1 flex-col gap-2">
                <USkeleton class="h-4 w-2/5" />
                <USkeleton class="h-3.5 w-3/5" />
              </div>
            </div>
          </div>
          <UEmpty
            icon="i-lucide-inbox"
            title="No requests yet"
            description="When someone asks for a movie or series, it shows up here."
            :actions="[{ label: 'Find something', color: 'neutral', variant: 'soft' }]"
          />
          <ErrorState
            title="Couldn't load your requests"
            description="The server didn't answer. Try again in a moment."
            :retrying="retrying"
            @retry="retry"
          />
        </section>
      </div>
    </main>
  </div>
</template>
