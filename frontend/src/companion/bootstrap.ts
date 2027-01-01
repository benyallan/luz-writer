// Chooses the app of this window (LW-104): the page of a companion window,
// ?companion=true&windowId=<id>, at first with &token=<token>, or the main window.
import type { Component } from 'vue'
import App from '../App.vue'
import { readWindowContext } from '../bridge'
import CompanionApp from './CompanionApp.vue'

/** The root component for a location search string. Without a window id it is the main window. */
export function rootComponent(search: string): Component {
  return readWindowContext(search).companion ? CompanionApp : App
}
