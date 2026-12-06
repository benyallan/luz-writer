// Package fsutil provides filesystem primitives shared by the Core: AtomicWriteFile (write to a
// temp file, fsync, rename) and SafeJoin (resolve user-controlled paths inside a root and reject
// traversal with ERR_PATH_TRAVERSAL).
//
// Governing spec: specs/00 §5; decision D-04.
package fsutil
