package server_test

import (
	"sync"
	"testing"

	"github.com/paulpham157/sdf/internal/otlpgrpc"
	"github.com/paulpham157/sdf/internal/server"
)

var (
	grpcMu    sync.Mutex
	grpcSides = map[*server.Server]*otlpgrpc.Side{}
)

func grpcSide(t *testing.T, srv *server.Server) *otlpgrpc.Side {
	t.Helper()
	grpcMu.Lock()
	if side, ok := grpcSides[srv]; ok {
		grpcMu.Unlock()
		return side
	}
	host := srv.Host
	if host == "" {
		host = "127.0.0.1"
	}
	side, err := otlpgrpc.Attach(srv, host, 0)
	if err != nil {
		grpcMu.Unlock()
		t.Fatal(err)
	}
	grpcSides[srv] = side
	grpcMu.Unlock()
	return side
}

func grpcAddr(t *testing.T, srv *server.Server) string {
	t.Helper()
	return grpcSide(t, srv).Address()
}
