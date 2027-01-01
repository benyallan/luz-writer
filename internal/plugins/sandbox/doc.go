// Package sandbox runs the backend script of a plugin (dist/backend.js) in a goja VM of its own. The
// script sees the ECMAScript globals and the luz object, and nothing else: no files, network, process,
// require or timers.
//
// The VM is in the process of the app. An endless loop, endless recursion, a slow regular expression
// and a heap that keeps growing are stopped (see Limits). A script that asks for a huge block of memory
// in one step, as "a".repeat(2**33) does, still ends the app: Go cannot recover from that. See ADR-0001,
// decision 5.
//
// Governing spec: specs/05 §3.
package sandbox
