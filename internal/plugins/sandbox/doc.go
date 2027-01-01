// Package sandbox runs the backend script of a plugin (dist/backend.js) in a goja VM, in a process of its
// own. The script sees the ECMAScript globals and the luz object, and nothing else: no files, network,
// process, require or timers.
//
// The process is this executable, started again with WorkerArg (see RunWorkerIfRequested). goja has no
// memory limit, and Go cannot recover when memory runs out, so a script can always end the process that
// it is in: here that is only its own. Runtime is the side of the app, worker that of the script. They
// exchange frames (see frame) over stdin and stdout of the worker.
//
// Governing spec: specs/05 §3. See ADR-0001, decision 5.
package sandbox
