import type { User } from '@/client/types.gen'
import { type TableColumn, type TableAction } from '../types'

export const userColumns: TableColumn<User>[] = [
  {
    key: 'email',
    label: 'Email',
    sortable: true,
    filterable: true,
  },
  {
    key: 'username',
    label: 'Username',
    sortable: true,
    filterable: true,
  },
  {
    key: 'roles',
    label: 'Role',
    sortable: false,
    width: '220px',
    render: (_value: unknown, user: User) => {
      const roleName = user.roles?.[0]?.name ?? 'none'
      const colorMap: Record<string, string> = {
        admin: 'bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-200',
        requester: 'bg-blue-100 text-blue-800 dark:bg-blue-900 dark:text-blue-200',
      }
      const colorClass = colorMap[roleName] ?? colorMap.requester
      const roleBadge = `<span class="inline-flex items-center px-2 py-1 rounded-full text-xs font-medium ${colorClass}">${roleName}</span>`
      // Request settings only take effect on requesters; an admin's role grants everything.
      if (roleName !== 'requester') return roleBadge
      const settingBadge = (label: string) =>
        `<span class="inline-flex items-center px-1.5 py-0.5 rounded border text-[10px] font-medium text-muted-foreground">${label}</span>`
      const badges = [
        user.autoApprove ? settingBadge('Auto-approve') : '',
        user.allow4k ? settingBadge('4K') : '',
      ].join('')
      return badges
        ? `<div class="flex flex-wrap items-center gap-1">${roleBadge}${badges}</div>`
        : roleBadge
    },
  },
  {
    key: 'isActive',
    label: 'Status',
    sortable: true,
    width: '120px',
    align: 'center',
    render: (value: boolean) => {
      return value
        ? '<span class="inline-flex items-center px-2 py-1 rounded-full text-xs font-medium bg-green-100 text-green-800 dark:bg-green-900 dark:text-green-200">Active</span>'
        : '<span class="inline-flex items-center px-2 py-1 rounded-full text-xs font-medium bg-gray-100 text-gray-800 dark:bg-gray-700 dark:text-gray-300">Inactive</span>'
    },
  },
  {
    key: 'createdAt',
    label: 'Created',
    sortable: true,
    width: '150px',
    render: (value: string) => {
      return new Date(value).toLocaleDateString()
    },
  },
]

export const createUserActions = (
  onEdit: (user: User) => void,
  onDelete: (user: User) => void,
): TableAction<User>[] => [
  {
    key: 'edit',
    label: 'Edit',
    severity: 'primary',
    variant: 'text',
    command: onEdit,
  },
  {
    key: 'delete',
    label: 'Delete',
    severity: 'danger',
    variant: 'text',
    command: onDelete,
  },
]
