.PHONY: ui test run-example build-example-local build-example clean

ui:
	cd ui && pnpm install --frozen-lockfile || pnpm install
	cd ui && pnpm build

test:
	CGO_ENABLED=0 go test -v ./...

run-example:
	CGO_ENABLED=0 go run ./examples/lead-triage --local

build-example-local:
	mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/lead-triage$(shell go env GOEXE) ./examples/lead-triage
	./bin/lead-triage$(shell go env GOEXE) --validate
	ls -lh bin/lead-triage$(shell go env GOEXE)

build-example: ui
	mkdir -p bin
	CGO_ENABLED=0 go run ./examples/lead-triage --validate
	CGO_ENABLED=0 go run ./examples/lead-triage --drop-manifest
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/lead-triage-linux-amd64 ./examples/lead-triage
	ls -lh bin/lead-triage-linux-amd64

clean:
	rm -rf bin .flow-data
