module github.com/runcoil/runcoil/e2e

go 1.27

replace (
	github.com/runcoil/runcoil/proto => ../proto
	github.com/runcoil/runcoil/sdks/go => ../sdks/go
)

require (
	github.com/jackc/pgx/v5 v5.13.0
	github.com/runcoil/runcoil/sdks/go v0.0.0
	github.com/stretchr/testify v1.12.1
)

require (
	buf.build/gen/go/bufbuild/protovalidate/protocolbuffers/go v1.36.12-20261204210525-474a40234d2e.2 // indirect
	connectrpc.com/connect/v2 v2.2.0 // indirect
	github.com/coder/websocket v1.8.15 // indirect
	github.com/jackc/pgpassfile v1.0.0 // indirect
	github.com/jackc/pgservicefile v0.0.0-20240606120523-5a60cdf6a761 // indirect
	github.com/jackc/puddle/v2 v2.2.3 // indirect
	github.com/runcoil/runcoil/proto v0.1.8 // indirect
	go.yaml.in/yaml/v3 v3.0.6 // indirect
	golang.org/x/sync v0.22.0 // indirect
	golang.org/x/text v0.41.0 // indirect
	google.golang.org/protobuf v1.36.12 // indirect
)
