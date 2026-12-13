package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	collogspb "go.opentelemetry.io/proto/otlp/collector/logs/v1"
	coltracepb "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/paulpham157/sdf/internal/cli"
	"github.com/paulpham157/sdf/internal/sdfserver"
)

func TestSDFBinaryOmitsUIAndGRPC(t *testing.T) {
	root := moduleRoot(t)
	sdf := goListDeps(t, root, "./cmd/sdf")
	for _, banned := range []string{
		"github.com/paulpham157/sdf/internal/ui",
		"google.golang.org/grpc",
	} {
		if depListHas(sdf, banned) {
			t.Fatalf("./cmd/sdf imports %s", banned)
		}
	}
	server := goListDeps(t, root, "./cmd/sdf-server")
	for _, need := range []string{
		"github.com/paulpham157/sdf/internal/ui",
		"google.golang.org/grpc",
	} {
		if !depListHas(server, need) {
			t.Fatalf("./cmd/sdf-server does not import %s", need)
		}
	}
}

func depListHas(list, path string) bool {
	for _, line := range strings.Split(strings.TrimSpace(list), "\n") {
		if line == path {
			return true
		}
	}
	return false
}

func goListDeps(t *testing.T, root, pkg string) string {
	t.Helper()
	cmd := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", pkg)
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list -deps %s: %v\n%s", pkg, err, out)
	}
	return string(out)
}

func TestServeHTTPOnlyWritesTheSharedStore(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_DB", "")
	httpPort := sparePort(t)
	dbPath := filepath.Join(home, ".sdf", "data", "sdf-telemetry.sqlite")
	done := make(chan int, 1)
	go func() {
		done <- cli.Main([]string{"serve", "--host", "127.0.0.1", "--port", httpPort})
	}()
	registerServeStop(done)
	t.Cleanup(func() { stopServe(t, done) })
	base := "http://127.0.0.1:" + httpPort
	if err := waitForServe(base+"/health", done); err != nil {
		t.Fatal(err)
	}
	for _, addr := range []string{"127.0.0.1:4317", "127.0.0.1:4318", "127.0.0.1:4320"} {
		if portOpen(addr) {
			t.Fatalf("default listener %s is open", addr)
		}
	}
	api, err := http.Get(base + "/api/summary")
	if err != nil {
		t.Fatal(err)
	}
	apiBody, _ := io.ReadAll(api.Body)
	api.Body.Close()
	if api.StatusCode == 200 {
		t.Fatalf("OTLP/HTTP port served /api/summary: %s", apiBody)
	}
	page, err := http.Get(base + "/")
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if page.StatusCode == 200 && bytes.Contains(pageBody, []byte("<!DOCTYPE html")) {
		t.Fatal("OTLP/HTTP port served the UI")
	}
	body := []byte(`{"resourceSpans":[{"resource":{"attributes":[{"key":"service.name","value":{"stringValue":"claude-code"}}]},"scopeSpans":[{"spans":[{"traceId":"0102030405060708090a0b0c0d0e0f10","spanId":"0102030405060708","name":"claude_code.interaction","startTimeUnixNano":"1000000000","endTimeUnixNano":"2000000000","attributes":[{"key":"session.id","value":{"stringValue":"solo-http"}},{"key":"gen_ai.usage.input_tokens","value":{"intValue":"3"}},{"key":"gen_ai.usage.output_tokens","value":{"intValue":"1"}}]}]}]}]}`)
	post := postOTLP(t, base+"/v1/traces", "", body)
	if post.statusCode != 200 {
		t.Fatalf("POST traces: %d %s", post.statusCode, post.body)
	}
	stopServe(t, done)
	out := run(t, "summary", "--prices", "bundled")
	if out.code != 0 || !strings.Contains(out.stdout, "session solo-http") {
		t.Fatalf("summary of shared store: %d %s%s", out.code, out.stdout, out.stderr)
	}
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join("sdf-telemetry.sqlite")); err == nil {
		t.Fatal("opened a database in the working directory")
	}
}

func TestServerKeepsHTTPGRPCAndUI(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("SDF_DB", "")
	httpPort := sparePort(t)
	grpcPort := sparePort(t)
	uiPort := sparePort(t)
	uiAddr := "127.0.0.1:" + uiPort
	done := make(chan int, 1)
	go func() {
		var stdout, stderr bytes.Buffer
		done <- sdfserver.Run([]string{
			"--host", "127.0.0.1",
			"--port", httpPort,
			"--grpc-port", grpcPort,
			"--ui-addr", uiAddr,
			"--db", filepath.Join(home, "server.sqlite"),
		}, &stdout, &stderr)
	}()
	registerServeStop(done)
	t.Cleanup(func() { stopServe(t, done) })
	base := "http://127.0.0.1:" + httpPort
	if err := waitForServe(base+"/health", done); err != nil {
		t.Fatal(err)
	}
	waitForListener(t, "http://"+uiAddr+"/")
	api, err := http.Get("http://" + uiAddr + "/api/summary")
	if err != nil {
		t.Fatal(err)
	}
	apiBody, _ := io.ReadAll(api.Body)
	api.Body.Close()
	if api.StatusCode != 200 || !strings.Contains(string(apiBody), "sessions") {
		t.Fatalf("/api/summary %d %s", api.StatusCode, apiBody)
	}
	post := postOTLP(t, base+"/v1/logs", "", []byte(`{"resourceLogs":[]}`))
	if post.statusCode != 200 {
		t.Fatalf("HTTP logs: %d %s", post.statusCode, post.body)
	}
	conn, err := grpc.NewClient("127.0.0.1:"+grpcPort, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err = coltracepb.NewTraceServiceClient(conn).Export(ctx, &coltracepb.ExportTraceServiceRequest{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = collogspb.NewLogsServiceClient(conn).Export(ctx, &collogspb.ExportLogsServiceRequest{})
	if err != nil {
		t.Fatal(err)
	}
	page, err := http.Get("http://" + uiAddr + "/")
	if err != nil {
		t.Fatal(err)
	}
	pageBody, _ := io.ReadAll(page.Body)
	page.Body.Close()
	if page.StatusCode != 200 || !bytes.Contains(pageBody, []byte("<!DOCTYPE html")) {
		n := len(pageBody)
		if n > 200 {
			n = 200
		}
		t.Fatalf("UI %d %s", page.StatusCode, pageBody[:n])
	}
	var summary map[string]any
	if err := json.Unmarshal(apiBody, &summary); err != nil {
		t.Fatal(err)
	}
}

func sparePort(t *testing.T) string {
	t.Helper()
	for range 20 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		_, port, err := net.SplitHostPort(ln.Addr().String())
		ln.Close()
		if err != nil {
			t.Fatal(err)
		}
		if port == "4317" || port == "4318" || port == "4320" {
			continue
		}
		return port
	}
	t.Fatal("no spare port")
	return ""
}

func portOpen(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 50*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}
