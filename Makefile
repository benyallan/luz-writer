.PHONY: fmt-check vet test fe-check check dev build

# fmt-check: fail if any Go file is not gofmt-formatted.
fmt-check:
	test -z "$$(gofmt -l .)"

# vet: static analysis of every Go package.
vet:
	go vet ./...

# test: every Go test with the race detector (mandatory).
test:
	go test -race ./...

# fe-check: frontend type-check, unit tests and lint.
fe-check:
	cd frontend && npm run type-check && npm run test -- --run && npm run lint

# check: all mandatory gates (Go and frontend).
check: fmt-check vet test fe-check

# dev: run the app in Wails dev mode.
dev:
	wails dev

# build: clean production build.
build:
	wails build -clean
