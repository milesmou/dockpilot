.PHONY: ui test build build-linux dev

ui:
	cd web && npm install && npm run build

test:
	go test -v ./...

build: ui
	mkdir -p dist
	go build -ldflags="-s -w" -o dist/dockpilot ./cmd/dockpilot

build-linux: ui
	mkdir -p dist
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -ldflags="-s -w" -o dist/dockpilot-linux-amd64 ./cmd/dockpilot

dev:
	go run ./cmd/dockpilot --runtime mock --data-dir ./devdata --base-domain api.example.com
