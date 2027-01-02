import { createContext } from 'react'
import type { ReactNode } from 'react'

// The page header shows the account avatar on a phone. AppShell supplies it so
// every page keeps the same first row: title on the left, avatar on the right.
export const HeaderAvatarContext = createContext<ReactNode>(null)
