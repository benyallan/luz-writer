// Package luzapi has the namespaces of the luz object that the script of a plugin sees: each extension
// point of specs/05 §4 that the script calls is a sandbox.Namespace here. The sandbox checks the permission of a
// namespace; this package checks the arguments.
//
// It is not part of package plugins because sandbox imports that.
package luzapi
