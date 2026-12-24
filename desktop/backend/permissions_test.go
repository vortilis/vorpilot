package backend

// permissions_test.go — the permissions report on its way to the frontend: the
// lists are never null in JSON, and a report larger than gRPC's own message
// limit gets through.

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	scoutv1 "vortilis.com/vorpilot/gen/go/scout/v1"
)

func TestConvertAllPermissionsResponse_NoNulls(t *testing.T) {
	out, err := json.Marshal(convertAllPermissionsResponse(&scoutv1.GetAllPermissionsResponse{}))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(out), "null") {
		t.Fatalf("an empty report has null in it: %s", out)
	}
}

type bigReportServer struct {
	scoutv1.UnimplementedAuthServiceServer
	asked []string
}

func (s *bigReportServer) GetAllPermissions(_ context.Context, req *scoutv1.GetAllPermissionsRequest) (*scoutv1.GetAllPermissionsResponse, error) {
	s.asked = req.GetNamespaces()
	rules := []*scoutv1.ResourceRule{{Verbs: []string{"get"}, ApiGroups: []string{""}, Resources: []string{strings.Repeat("r", 8<<10)}}}
	resp := &scoutv1.GetAllPermissionsResponse{Namespaces: map[string]*scoutv1.PermissionSet{}, NamespacesProblem: "Refresh in a moment."}
	for i := range 1000 { // 8 MiB
		resp.Namespaces[fmt.Sprintf("ns-%d", i)] = &scoutv1.PermissionSet{ResourceRules: rules}
	}
	return resp, nil
}

func TestGetAllPermissions_LargerThanTheDefaultMessage(t *testing.T) {
	listener := bufconn.Listen(1 << 20)
	server, auth := grpc.NewServer(), &bigReportServer{}
	scoutv1.RegisterAuthServiceServer(server, auth)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) { return listener.Dial() }),
		grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	backend := &ScoutBackend{authClient: scoutv1.NewAuthServiceClient(conn)}
	report, err := backend.GetAllPermissions("prod", []string{"ns-1"})
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Namespaces) != 1000 || report.NamespacesProblem == "" || len(auth.asked) != 1 {
		t.Fatalf("%d namespaces, problem %q, asked for %v", len(report.Namespaces), report.NamespacesProblem, auth.asked)
	}
}
