.PHONY: run build test test-integration cover fmt vet check swagger

run:
	go run ./cmd/api

build:
	go build ./...

test:
	go test ./...

test-integration:
	go test -tags=integration -count=1 -v ./...

cover:
	go test ./... -coverprofile=coverage.out
	go tool cover -func=coverage.out

fmt:
	gofmt -w .

vet:
	go vet ./...

check: fmt vet test build

swagger:
	swag init -g cmd/api/main.go -o docs
