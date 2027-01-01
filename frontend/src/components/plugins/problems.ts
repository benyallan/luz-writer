import type { BridgeError } from '../../bridge'

/** The text of an error for the author. Go has one for most; these codes say what to do. */
export function problemText(e: BridgeError): string {
  switch (e.code) {
    case 'ERR_PLUGIN_SIGNATURE':
      return 'This package was not installed: it is damaged, or Luz Writer does not know its publisher.'
    case 'ERR_LICENSE_REQUIRED':
      return 'This license is not valid for this plugin.'
    case 'ERR_PATH_TRAVERSAL':
      return 'Luz Writer cannot use the folder of this plugin on this computer.'
    case 'ERR_INTERNAL':
      return 'Something went wrong. Try again.'
    default:
      return `${e.message.charAt(0).toUpperCase()}${e.message.slice(1)}.`
  }
}
