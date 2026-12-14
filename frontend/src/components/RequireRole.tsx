import React from 'react'
import { Navigate } from 'react-router'

import { useAuth } from '../hooks/useAuth'

import type { UserRole } from '../api/users'

interface RequireRoleProps {
  allowed: UserRole[]
  children: React.ReactNode
}

const RequireRole: React.FC<RequireRoleProps> = ({ allowed, children }) => {
  const { user } = useAuth()

  if (!user) {
    return <Navigate to="/login" replace />
  }

  if (!allowed.includes(user.role)) {
    const redirectTarget = user.role === 'passthrough' ? '/passthrough' : '/'
    return <Navigate to={redirectTarget} replace />
  }

  return children
}

export default RequireRole
