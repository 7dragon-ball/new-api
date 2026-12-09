/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import { render, screen } from '@testing-library/react'
import { describe, expect, it } from 'vitest'

import { ROLE } from '@/lib/roles'

import { ProfileHeader } from '../components/profile-header'
import type { UserProfile } from '../types'

function makeProfile(overrides: Partial<UserProfile> = {}): UserProfile {
  return {
    id: 1,
    username: 'alice',
    display_name: 'Alice',
    role: ROLE.USER,
    group: 'default',
    quota: 1000000,
    used_quota: 0,
    request_count: 0,
    status: 1,
    aff_count: 0,
    aff_quota: 0,
    aff_history_quota: 0,
    created_time: 0,
    ...overrides,
  }
}

describe('ProfileHeader phone display', () => {
  it('shows the bound phone number', () => {
    render(
      <ProfileHeader
        profile={makeProfile({ phone: '13800138000' })}
        loading={false}
      />
    )

    expect(screen.getByText('13800138000')).toBeTruthy()
  })

  it('omits the phone when the user has none', () => {
    render(
      <ProfileHeader profile={makeProfile({ phone: null })} loading={false} />
    )

    expect(screen.queryByText('13800138000')).toBeNull()
  })
})
