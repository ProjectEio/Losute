import type { Profile } from '@/core/model/dashboard'

// The empty value restores the system name instead of saving a custom alias.
export function nicknameForSettings(profile: Profile, name: string) {
  return name === profile.WindowsName ? '' : name
}
