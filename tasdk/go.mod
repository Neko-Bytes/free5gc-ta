module github.com/Neko-Bytes/free5gc-ta/tasdk

go 1.26.2

// Same versions as NFs/udr/go.mod, so importing tasdk does not upgrade UDR's gRPC.
require (
	google.golang.org/grpc v1.82.0
	google.golang.org/protobuf v1.36.11
)

require (
	golang.org/x/net v0.53.0 // indirect
	golang.org/x/sys v0.43.0 // indirect
	golang.org/x/text v0.36.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260414002931-afd174a4e478 // indirect
)
