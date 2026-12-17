import type { NuxtUIOptions } from '@nuxt/ui/vite'

// Changes to Nuxt UI's component styles, for the whole app. Colours come from the
// tokens in src/main.css.

// Anything tapped is at least 44px on a touch screen. Small controls keep their
// look and grow an invisible hit area instead.
const touch = 'pointer-coarse:min-h-11 pointer-coarse:min-w-11'
const touchRow = 'pointer-coarse:min-h-11 pointer-coarse:items-center'

// Nuxt UI's icons are a step larger than the text beside them.
function icons(size: 4 | 5) {
  const icon = size === 4 ? 'size-4' : 'size-5'
  return { leadingIcon: icon, trailingIcon: icon }
}

// Below 16px, iOS zooms the page when a field takes focus.
const field = 'pointer-coarse:min-h-11'
const fieldSize = { md: { base: 'text-sm/5 pointer-coarse:text-base/5', ...icons(4) } }

const popup = 'bg-elevated ring-accented'
const overlay = 'bg-black/60'

const menuItem = `${touchRow} data-highlighted:before:bg-accented/70`
const optionItem = `${touchRow} data-highlighted:not-data-disabled:before:bg-accented/70`

export const theme: NuxtUIOptions['ui'] = {
  colors: { neutral: 'neutral' },

  button: {
    slots: { base: `${touch} cursor-pointer` },
    variants: {
      size: {
        md: { base: 'px-3 pointer-coarse:px-4', ...icons(4) },
        xl: { base: 'px-4.5', ...icons(5) },
      },
      square: { true: 'justify-center' },
    },
    compoundVariants: [
      { size: 'md', square: true, class: 'p-2 pointer-coarse:p-2' },
      {
        color: 'neutral',
        variant: 'soft',
        class: 'bg-white/10 hover:bg-white/15 active:bg-white/15 disabled:bg-white/10',
      },
      {
        color: 'neutral',
        variant: 'ghost',
        class: 'hover:bg-white/10 active:bg-white/10',
      },
    ],
  },

  input: { slots: { base: field }, variants: { size: fieldSize } },
  textarea: { slots: { base: field }, variants: { size: fieldSize } },
  select: {
    slots: { base: `${field} cursor-pointer`, content: popup, item: optionItem },
    variants: { size: fieldSize },
  },
  selectMenu: {
    slots: { base: `${field} cursor-pointer`, content: popup, item: optionItem },
    variants: { size: fieldSize },
  },

  switch: {
    slots: {
      base: 'relative cursor-pointer data-[state=unchecked]:bg-white/20 pointer-coarse:after:absolute pointer-coarse:after:-inset-x-1.5 pointer-coarse:after:-inset-y-3.5',
      thumb: 'data-[state=unchecked]:bg-inverted',
    },
  },
  checkbox: {
    slots: {
      root: touchRow,
      base: 'relative cursor-pointer overflow-visible bg-white/5 ring-white/40 pointer-coarse:after:absolute pointer-coarse:after:-inset-3.5',
      indicator: 'rounded-sm',
      label: 'cursor-pointer',
    },
  },

  dropdownMenu: {
    slots: { content: popup },
    variants: {
      active: { false: { item: menuItem }, true: { item: touchRow } },
      size: { md: { itemLeadingIcon: 'size-4 mt-0.5 pointer-coarse:mt-0' } },
    },
  },
  tooltip: { slots: { content: popup } },
  toast: { slots: { root: popup } },
  toaster: {
    compoundVariants: [
      {
        position: ['bottom-left', 'bottom-center', 'bottom-right'],
        // Clears a phone's rounded screen corners, its home indicator and the app's tabs.
        class: {
          viewport:
            'bottom-[max(1rem,env(safe-area-inset-bottom))] pl-[env(safe-area-inset-left)] pr-[env(safe-area-inset-right)] max-md:bottom-[max(2rem,calc(env(safe-area-inset-bottom)+0.75rem),calc(var(--tab-bar)+0.75rem))]',
        },
      },
    ],
  },
  tabs: {
    slots: { trigger: 'cursor-pointer' },
    compoundVariants: [
      {
        orientation: 'horizontal',
        variant: 'link',
        class: { list: 'px-0 gap-6', trigger: `px-0 ${touchRow}` },
      },
      {
        // 44px in all: the list's padding counts towards each tab's hit area.
        orientation: 'horizontal',
        variant: 'pill',
        class: {
          trigger:
            'pointer-coarse:min-h-9 pointer-coarse:after:absolute pointer-coarse:after:inset-x-0 pointer-coarse:after:-inset-y-1',
        },
      },
      {
        color: ['primary', 'neutral'],
        variant: 'pill',
        class: {
          indicator: 'bg-accented',
          trigger: 'data-[state=active]:text-highlighted',
        },
      },
    ],
  },

  modal: {
    slots: {
      content: 'bg-elevated divide-y-0',
      header: 'min-h-0 pt-5 pb-0 sm:px-6',
      title: 'type-section',
      description: 'type-secondary',
      body: 'py-5 sm:py-5',
      footer: 'justify-end gap-2 pt-0 sm:pb-6',
      close: 'top-3 end-3',
    },
    variants: {
      overlay: { true: { overlay } },
      fullscreen: { false: { content: 'ring-accented' } },
    },
  },
  drawer: {
    slots: {
      overlay,
      content: 'bg-elevated ring-accented',
      container:
        'scroll-py-5 gap-5 pr-[max(1.25rem,env(safe-area-inset-right))] pl-[max(1.25rem,env(safe-area-inset-left))] pt-3 pb-[max(1.25rem,env(safe-area-inset-bottom))]',
      title: 'type-section',
      description: 'type-secondary',
      footer: 'gap-2',
    },
    compoundVariants: [
      {
        direction: 'bottom',
        inset: false,
        // Above the keyboard when there is one, and always below the status bar
        // (composables/useVisibleArea.ts). The part after it fills in around the
        // keyboard, which is see-through.
        class: {
          content:
            'bottom-(--keyboard,0px) max-h-[calc(var(--visible-height,var(--screen))-env(safe-area-inset-top)-0.5rem)] rounded-t-2xl after:absolute after:inset-x-0 after:top-full after:h-screen after:bg-inherit',
        },
      },
      { direction: ['top', 'bottom'], class: { handle: '!w-9 !h-1 !bg-white/25' } },
    ],
  },

  empty: { defaultVariants: { variant: 'naked' } },
  skeleton: { base: 'bg-white/8 motion-reduce:animate-none' },
}
