// What each permission lets a plugin do (references/05 §SANDBOX), in words for the author.

export interface PermissionText {
  text: string
  /** It can take something out of the project, or write files. */
  sensitive?: boolean
}

const TEXTS: Readonly<Record<string, PermissionText>> = {
  'workspace:read': { text: 'Read the texts, the structure and the properties of your project' },
  'workspace:annotate': { text: 'Add and change comments, and suggest changes to your texts. You accept or refuse each change' },
  'workspace:metadata': { text: 'Keep its own data in your project' },
  'build:postprocess': { text: 'Know when an export is done, and read its details, such as the number of pages' },
  'fs:export-write': { text: 'Write files in the exports folder of your project', sensitive: true },
  'network:https': { text: 'Use the internet. It can send what it reads in your project to other computers', sensitive: true },
}

/** An unknown permission is shown as it is, and as sensitive. */
export function permissionText(permission: string): PermissionText {
  return TEXTS[permission] ?? { text: permission, sensitive: true }
}
