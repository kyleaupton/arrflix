export interface NavLink {
  to: string
  label: string
  icon: string
}

export interface NavGroup {
  label?: string
  links: NavLink[]
}

/** A part of the app with its own list of pages, like Settings. */
export interface NavSection {
  to: string
  label: string
  groups: NavGroup[]
}

export const HOME: NavLink = { to: '/', label: 'Home', icon: 'i-lucide-house' }
export const SEARCH: NavLink = { to: '/search', label: 'Search', icon: 'i-lucide-search' }
export const LIBRARY: NavLink = { to: '/library', label: 'Library', icon: 'i-lucide-library' }
export const REQUESTS: NavLink = { to: '/requests', label: 'Requests', icon: 'i-lucide-inbox' }
export const DOWNLOADS: NavLink = {
  to: '/downloads',
  label: 'Downloads',
  icon: 'i-lucide-arrow-down-to-line',
}
export const MATCHING: NavLink = {
  to: '/matching',
  label: 'Matching',
  icon: 'i-lucide-file-question-mark',
}
export const NOTIFICATIONS: NavLink = {
  to: '/notifications',
  label: 'Notifications',
  icon: 'i-lucide-bell',
}
export const PREFERENCES: NavLink = {
  to: '/preferences',
  label: 'Preferences',
  icon: 'i-lucide-user-cog',
}
export const SETTINGS: NavLink = {
  to: '/settings',
  label: 'Settings',
  icon: 'i-lucide-settings-2',
}

export const SECTIONS: NavSection[] = [
  {
    to: SETTINGS.to,
    label: SETTINGS.label,
    groups: [
      {
        label: 'Workspace',
        links: [
          { to: '/settings/general', label: 'General', icon: 'i-lucide-sliders-horizontal' },
          { to: '/settings/users', label: 'Users', icon: 'i-lucide-users' },
          { to: '/settings/email', label: 'Email', icon: 'i-lucide-mail' },
        ],
      },
      {
        label: 'Finding releases',
        links: [
          { to: '/settings/indexers', label: 'Indexers', icon: 'i-lucide-search' },
          { to: '/settings/quality-profiles', label: 'Quality profiles', icon: 'i-lucide-gauge' },
        ],
      },
      {
        label: 'After the grab',
        links: [
          { to: '/settings/routing', label: 'Routing', icon: 'i-lucide-route' },
          { to: '/settings/downloaders', label: 'Downloaders', icon: 'i-lucide-download' },
          { to: '/settings/name-templates', label: 'Name templates', icon: 'i-lucide-tag' },
          { to: '/settings/libraries', label: 'Libraries', icon: 'i-lucide-library' },
        ],
      },
    ],
  },
  {
    to: PREFERENCES.to,
    label: PREFERENCES.label,
    groups: [
      {
        links: [
          { to: '/preferences/notifications', label: 'Notifications', icon: 'i-lucide-bell' },
          { to: '/preferences/devices', label: 'Devices', icon: 'i-lucide-monitor-smartphone' },
          { to: '/preferences/access-tokens', label: 'Access tokens', icon: 'i-lucide-key-round' },
          { to: '/preferences/developer', label: 'Developer', icon: 'i-lucide-code' },
        ],
      },
    ],
  },
]
