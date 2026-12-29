#!/usr/bin/env bash
# Fails when the app can reach code with a known vulnerability, the Go standard library included
# (LW-326); on Windows, already when it links the package. It needs govulncheck, jq and the
# network: `make vulncheck`, or the CI workflow "Vulnerabilities". GOOS selects the system.
set -euo pipefail

# Accepted vulnerabilities, one id a line with the reason. Remove a line once its fix is in go.mod;
# the script says when one is not needed any more.
accepted=(
  GO-2026-6862 # Wails, fixed in v2.13.0: only for a "*" in options.App.BindingsAllowedOrigins, which main.go does not set
)

# The build tags of `wails build`: without them Wails leaves its window out, and so would the scan.
# On macOS that part needs a macOS compiler, so there it is scanned without them.
tags=desktop,production,webkit2_41
if [[ $(go env GOOS) == darwin && $(go env GOHOSTOS) != darwin ]]; then tags=; fi

# With -format json, govulncheck fails only when the scan itself fails.
report=$(govulncheck -format json -tags "$tags" ./...)
# A finding whose trace starts at a function is code that the app can reach. On Windows, WebView2
# calls Go through callbacks that govulncheck cannot follow, so there a linked package is enough.
level=function
if [[ $(go env GOOS) == windows ]]; then level=package; fi
found=$(jq -r --arg level "$level" 'select(.finding.trace[0][$level]) | .finding | "\(.osv) \(.trace[0].module)@\(.trace[0].version), fixed in \(.fixed_version // "no version yet")"' <<<"$report" | sort -u)

bad=0
while read -r id rest; do
  [[ -z $id ]] && continue
  if [[ " ${accepted[*]} " == *" $id "* ]]; then
    echo "accepted: $id $rest"
  else
    echo "VULNERABLE: $id $rest https://pkg.go.dev/vuln/$id"
    bad=1
  fi
done <<<"$found"
if [[ $(go env GOOS) != darwin ]]; then
  for id in "${accepted[@]}"; do
    [[ $found == *"$id "* ]] || echo "note: $id is not found any more; remove it from the accepted list"
  done
fi
[[ $bad == 0 ]] && echo "ok: no other known vulnerability in reachable code ($(go env GOOS), $(go env GOVERSION))"
exit "$bad"
