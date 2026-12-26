FROM golang:1.27.1 AS goose-build
RUN CGO_ENABLED=0 go install -tags="no_clickhouse no_libsql no_mssql no_mysql no_sqlite3 no_vertica no_ydb" github.com/pressly/goose/v3/cmd/goose@v3.24.1

FROM scratch AS migrate
COPY --from=goose-build /go/bin/goose /goose
COPY migrations /migrations
USER 10001:10001
ENTRYPOINT ["/goose"]

FROM golang:1.27.1 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
ARG SERVICE=api
COPY cmd/${SERVICE} ./cmd/${SERVICE}
COPY internal ./internal
COPY docs/docs.go ./docs/
RUN CGO_ENABLED=0 go build -o /server ./cmd/${SERVICE}

FROM scratch AS server
COPY --from=build /server /server
USER 10001:10001
ENTRYPOINT ["/server"]
