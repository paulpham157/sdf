package otlpgrpc

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func (g *Side) authInterceptor(ctx context.Context, req any, _ *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	if g != nil && g.srv != nil && g.srv.Team != nil {
		actor, err := g.teamActor(ctx)
		if err != nil {
			return nil, err
		}
		return handler(context.WithValue(ctx, actorKey{}, actor), req)
	}
	if err := g.checkGRPCAuth(ctx); err != nil {
		return nil, err
	}
	return handler(ctx, req)
}

func (g *Side) streamAuthInterceptor(srv any, ss grpc.ServerStream, _ *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	if err := g.checkGRPCAuth(ss.Context()); err != nil {
		return err
	}
	return handler(srv, ss)
}

type actorKey struct{}

func (g *Side) teamActor(ctx context.Context) (string, error) {
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get("origin")) > 0 {
		return "", status.Error(codes.PermissionDenied, "origin refused")
	}
	raw := ""
	if values := md.Get("authorization"); len(values) == 1 {
		raw = values[0]
	}
	actor, code := g.srv.Team.Authorize(raw, "POST", "/v1/traces")
	switch code {
	case 0:
		return actor, nil
	case 401:
		return "", status.Error(codes.Unauthenticated, "unauthenticated")
	case 403:
		return "", status.Error(codes.PermissionDenied, "token lacks the ingest:write scope")
	default:
		return "", status.Error(codes.Unavailable, "auth unavailable")
	}
}

func (g *Side) checkGRPCAuth(ctx context.Context) error {
	if g != nil && g.srv != nil && g.srv.Team != nil {
		_, err := g.teamActor(ctx)
		return err
	}
	if g == nil || g.srv == nil || g.srv.Token == "" {
		return nil
	}
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return status.Error(codes.Unauthenticated, "unauthenticated")
	}
	values := md.Get("authorization")
	// More than one authorization value is ambiguous; reject rather than
	// picking the first.
	if len(values) != 1 || !g.srv.Authorized(values[0]) {
		return status.Error(codes.Unauthenticated, "unauthenticated")
	}
	return nil
}
