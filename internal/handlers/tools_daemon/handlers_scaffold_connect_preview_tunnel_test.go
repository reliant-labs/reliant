// yours: scaffolded once, never touched again — forge will not overwrite this file.
// Rename it freely once it holds real tests (e.g. to rpc_connect_preview_tunnel_test.go, beside the handler), or delete it:
// .forge/scaffolded/ records that forge wrote it, so forge never writes it again, even if ConnectPreviewTunnel is re-stubbed.
// ONE RPC PER FILE, no package-level identifiers, so two RPCs' owners never collide; CRUD RPCs are
// tested in handlers_crud_test.go.
// ConnectPreviewTunnel is a BIDIRECTIONAL stream, so no case is scaffolded: connect-go carries it only over HTTP/2.
// Serve svc.Register from httptest.NewUnstartedServer with EnableHTTP2 and StartTLS, dial its Client(), and
// build svc with tools_daemon.NewTestToolsDaemon(t) (helpers_gen_test.go). Depth: `forge skill load testing/patterns`.
package tools_daemon_test
