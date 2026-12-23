// A rules, Organize or automatic run, or a bulk edit, that can be undone.
export type Run = {
  id: number
  origin: 'rules' | 'organize' | 'auto' | 'bulk_edit'
  changed: number
  created_at: string
}

// What an undo put back, and what it left alone because it changed since or
// is in use now.
export type Undone = {
  restored: number
  kept: number
  kept_categories: number
}
