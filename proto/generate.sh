#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
if [ "$(protoc --version)" != "libprotoc 30.2" ]; then
    echo "Для генерации нужен protoc 30.2" >&2
    exit 1
fi

export GOBIN="$(pwd)/bin"
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.36.6
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@v1.5.1

export PATH="$GOBIN:$PATH"
mkdir -p internal/gen
protoc -I proto \
    --go_out=internal/gen --go_opt=paths=source_relative \
    --go-grpc_out=internal/gen --go-grpc_opt=paths=source_relative \
    proto/catalog/v1/catalog.proto proto/cart/v1/cart.proto
