.PHONY: fmt-check vet test fe-check notices notices-check vulncheck check dev build

# fmt-check: fail if any Go file of the repository is not gofmt-formatted. New files count, ignored
# ones (node_modules) do not. The first line fails where there is no git repository.
fmt-check:
	@git rev-parse --git-dir >/dev/null
	@out=$$(git ls-files -coz --exclude-standard '*.go' | xargs -0 gofmt -l) && echo "$$out" && test -z "$$out"

# vet: static analysis of every Go package.
vet:
	go vet ./...

# test: every Go test with the race detector (mandatory).
test:
	go test -race ./...

# fe-check: frontend type-check, unit tests and lint.
fe-check:
	cd frontend && npm run type-check && npm run test -- --run && npm run lint

# notices: write THIRD_PARTY_NOTICES.md (run it after a change in the dependencies).
notices:
	go run ./tools/notices

# notices-check: fail if THIRD_PARTY_NOTICES.md is stale. It uses no network.
notices-check:
	go run ./tools/notices -check

# vulncheck: fail if the app can reach code with a known vulnerability. It uses the network, and needs
# jq and `go install golang.org/x/vuln/cmd/govulncheck@v1.11.0`.
vulncheck:
	tools/vulncheck.sh

# check: all mandatory gates (Go and frontend).
check: fmt-check vet test fe-check notices-check

# dev: run the app in Wails dev mode.
dev:
	wails dev

# build: clean production build.
build:
	wails build -clean
