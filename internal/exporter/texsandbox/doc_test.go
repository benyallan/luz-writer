// Package texsandbox holds the opt-in TeX sandbox probe of ADR-0002 R-11. Its tests build only
// with the texproof tag:
//
//	go test -tags texproof -count=1 -v ./internal/exporter/texsandbox/
//
// Without the tag this file keeps the package buildable, and nothing runs.
package texsandbox
