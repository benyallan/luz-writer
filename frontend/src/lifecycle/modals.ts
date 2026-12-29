// The dialogs of a pane (ModalBox). The window behind them is inert while one shows; they are inert
// themselves while the question about quitting is in front of them.
import { computed, ref } from 'vue'

export const openModals = ref(0)
export const modalOpen = computed<boolean>(() => openModals.value > 0)
export const modalsCovered = ref(false)
