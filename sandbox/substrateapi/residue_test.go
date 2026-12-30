package substrateapi

import (
	"context"
	"errors"
	"testing"

	"google.golang.org/grpc"
)

// TestControlHandlersDecodeErrorAndInterceptor drives every generated unary
// handler through its two untested arms: a request that fails to decode, and
// dispatch through a server interceptor (crux#595).
func TestControlHandlersDecodeErrorAndInterceptor(t *testing.T) {
	srv := UnimplementedControlServer{}
	if len(Control_ServiceDesc.Methods) == 0 {
		t.Fatal("no methods in Control_ServiceDesc")
	}
	for _, m := range Control_ServiceDesc.Methods {
		m := m
		t.Run(m.MethodName, func(t *testing.T) {
			decErr := errors.New("decode failed")
			if _, err := m.Handler(srv, context.Background(), func(interface{}) error { return decErr }, nil); !errors.Is(err, decErr) {
				t.Fatalf("decode error = %v, want %v", err, decErr)
			}
			var gotMethod string
			intercept := func(ctx context.Context, req interface{}, info *grpc.UnaryServerInfo, h grpc.UnaryHandler) (interface{}, error) {
				gotMethod = info.FullMethod
				return h(ctx, req)
			}
			_, err := m.Handler(srv, context.Background(), func(interface{}) error { return nil }, intercept)
			if err == nil {
				t.Fatal("unimplemented server returned no error through the interceptor")
			}
			if gotMethod == "" {
				t.Fatal("interceptor was not invoked")
			}
		})
	}
}
