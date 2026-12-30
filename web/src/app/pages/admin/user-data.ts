import { Permission, Role, type User } from '@gen/fractal/v1/user_pb';

export const ROLE_NAMES: Record<Role, string> = {
  [Role.ROLE_UNSPECIFIED]: '',
  [Role.OWNER]: 'Owner',
  [Role.ADMIN]: 'Admin',
  [Role.MEMBER]: 'Member',
  [Role.GUEST]: 'Guest',
};

/** The roles that can be given. There is one owner, made by setup. */
export const GIVEN_ROLES = [Role.ADMIN, Role.MEMBER, Role.GUEST];

export const PERMISSIONS = [
  { value: Permission.LIBRARY_READ, label: 'Library read', grants: 'Browse, search and play.' },
  {
    value: Permission.TRANSCODE_MANAGE,
    label: 'Transcode manage',
    grants: 'Queue and manage transcode jobs.',
  },
  {
    value: Permission.MEDIA_DELETE,
    label: 'Media delete',
    grants: 'Delete titles and transcoded copies.',
  },
  {
    value: Permission.METADATA_EDIT,
    label: 'Metadata edit',
    grants: 'Edit titles, artwork, subtitles and markers.',
  },
  {
    value: Permission.SERVER_MANAGE,
    label: 'Server manage',
    grants: 'Settings, storage, libraries, users and workers.',
  },
];

export const permissionLabel = (permission: Permission) =>
  PERMISSIONS.find((p) => p.value === permission)?.label ?? '';

/** Whether a role holds a permission with no override. */
export function roleHas(role: Role, permission: Permission): boolean {
  if (role === Role.OWNER || role === Role.ADMIN) {
    return true;
  }
  if (permission === Permission.LIBRARY_READ) {
    return true;
  }
  return role === Role.MEMBER && permission === Permission.TRANSCODE_MANAGE;
}

export type Override = '' | '+' | '-';

export function overrideOf(overrides: string[], permission: Permission): Override {
  const name = Permission[permission];
  return overrides.includes(`+${name}`) ? '+' : overrides.includes(`-${name}`) ? '-' : '';
}

export const displayNameOf = (user: User) => user.displayName || user.username;

/** A user's limit on streams at once. */
export function streamLimit(limit: number): string {
  if (limit === 0) {
    return 'Server default';
  }
  return limit < 0 ? 'Unlimited' : `At most ${limit}`;
}
