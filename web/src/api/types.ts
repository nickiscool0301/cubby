export interface ApiNode {
  id: string
  space_id: string
  parent_id: string | null
  kind: 'folder' | 'file'
  name: string
  size?: number
  mime_type?: string
  created_by: string
  created_at: string
  updated_at: string
}
export interface Space {
  id: string
  kind: 'personal' | 'shared'
  name: string
  root_id: string
}
export interface Me {
  user: { id: string; username: string; is_admin: boolean }
  spaces: Space[]
}
export interface PathItem {
  id: string
  name: string
}
export interface NodeDetail {
  node: ApiNode
  path: PathItem[]
}
export type OnConflict = 'fail' | 'replace' | 'keep_both'
