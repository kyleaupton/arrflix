import type { InvitesCreateBody, UsersAssignRoleBody } from '@/client/types.gen'

export type AssignableRole = NonNullable<InvitesCreateBody['role']> & UsersAssignRoleBody['role']

/**
 * The roles a user can be invited with or assigned. Pickers list these rather
 * than the roles endpoint, so a role the catalog gains is never offered by
 * accident.
 */
export const ASSIGNABLE_ROLES: readonly AssignableRole[] = ['requester', 'admin']

export function isAssignableRole(name: unknown): name is AssignableRole {
  return ASSIGNABLE_ROLES.includes(name as AssignableRole)
}
