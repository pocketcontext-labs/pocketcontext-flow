.PHONY: ui test build-example clean

ui:
	cd ui && pnpm install --frozen-lockfile || pnpm install
	cd ui && pnpm build

test:
	CGO_ENABLED=0 go test -race -v ./...

build-example: ui
	mkdir -p bin
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="-s -w" -o bin/lead-triage-linux-amd64 ./examples/lead-triage
	./bin/lead-triage-linux-amd64 --validate
	./bin/lead-triage-linux-amd64 --drop-manifest
	ls -lh bin/lead-triage-linux-amd64

clean:
	rm -rf bin .flow-data
