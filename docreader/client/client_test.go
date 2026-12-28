package client

import (
	"context"
	"encoding/base64"
	"io"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/somnifex/wekbgo/docreader/proto"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/resolver"
	"google.golang.org/grpc/status"
)

func TestNewClientDoesNotChangeGlobalGRPCResolver(t *testing.T) {
	previous := resolver.GetDefaultScheme()
	resolver.SetDefaultScheme("passthrough")
	t.Cleanup(func() { resolver.SetDefaultScheme(previous) })

	client, err := NewClientWithAuth("127.0.0.1:1", &AuthConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	if got := resolver.GetDefaultScheme(); got != "passthrough" {
		t.Fatalf("DocReader changed global gRPC resolver to %q", got)
	}
}

func init() {
	log.SetOutput(os.Stdout)
	log.SetFlags(log.LstdFlags | log.Lmicroseconds | log.Lshortfile)
	log.Println("INFO: Initializing DocReader client tests")
}

func requireLiveDocReaderClient(t *testing.T) *Client {
	t.Helper()

	addr := os.Getenv("DOCREADER_TEST_ADDR")
	if addr == "" {
		addr = "localhost:50051"
	}
	if token := os.Getenv("DOCREADER_TEST_TOKEN"); token != "" {
		t.Setenv("DOCREADER_ADDR", addr)
		t.Setenv("GRPC_AUTH_TOKEN", token)
	}
	client, err := NewClient(addr)
	if err != nil {
		t.Fatalf("Failed to create client: %v", err)
	}
	t.Cleanup(func() { client.Close() })

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := client.ListEngines(ctx, &proto.ListEnginesRequest{}); err != nil {
		if os.Getenv("DOCREADER_REQUIRE_LIVE_TESTS") != "true" && (status.Code(err) == codes.Unavailable || status.Code(err) == codes.DeadlineExceeded) {
			t.Skipf("DocReader not available at %s: %v", addr, err)
		}
		t.Fatalf("DocReader connection to %s: %v", addr, err)
	}

	return client
}

func TestReadURL(t *testing.T) {
	client := requireLiveDocReaderClient(t)
	client.SetDebug(true)
	url := os.Getenv("DOCREADER_TEST_URL")
	if url == "" {
		url = "https://example.com"
	}

	startTime := time.Now()
	resp, err := client.Read(
		context.Background(),
		&proto.ReadRequest{
			Url:   url,
			Title: "test",
		},
	)
	log.Printf("INFO: Read(URL) completed in %v", time.Since(startTime))

	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if resp.Error != "" {
		t.Fatalf("Read returned error: %s", resp.Error)
	}
	if strings.TrimSpace(resp.MarkdownContent) == "" {
		t.Error("Expected non-empty markdown content")
	}
	log.Printf("INFO: content_len=%d, images=%d", len(resp.MarkdownContent), len(resp.ImageRefs))
}

func TestAuthenticatedReadStream(t *testing.T) {
	if os.Getenv("DOCREADER_REQUIRE_LIVE_TESTS") != "true" {
		t.Skip("requires a dedicated authenticated DocReader")
	}
	client := requireLiveDocReaderClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	req := &proto.ReadRequest{FileName: "sample.md", FileType: "md", FileContent: []byte("# 文档解析测试")}
	stream, err := client.ReadStream(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	first, err := stream.Recv()
	if err != nil || first.GetMeta().GetError() != "" || !strings.Contains(first.GetMeta().GetMarkdownContent(), "文档解析测试") {
		t.Fatalf("unexpected stream response: %v, %v", first, err)
	}
	if _, err := stream.Recv(); err != io.EOF {
		t.Fatalf("unexpected stream termination: %v", err)
	}
	if os.Getenv("GRPC_TLS_ENABLED") == "true" {
		return
	}
	addr := os.Getenv("DOCREADER_TEST_ADDR")
	if addr == "" {
		addr = "localhost:50051"
	}
	guest, err := NewClientWithAuth(addr, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	if _, err := guest.Read(ctx, req); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing credentials on unary read: %v", err)
	}
	stream, err = guest.ReadStream(ctx, req)
	if err == nil {
		_, err = stream.Recv()
	}
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("missing credentials on streamed read: %v", err)
	}
}

func TestLiveMarkdownImageBoundaries(t *testing.T) {
	if os.Getenv("DOCREADER_REQUIRE_LIVE_TESTS") != "true" {
		t.Skip("requires a dedicated DocReader")
	}
	client := requireLiveDocReaderClient(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	const png = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGP4z8AAAAMBAQDJ/pLvAAAAAElFTkSuQmCC"
	const image = "![示例](data:image/png;base64," + png + ")"
	const literal = "![普通](logo.png) `" + image + "`\n![引用][ref] `" + image + "`\n\\" + image + " 后接 "
	req := &proto.ReadRequest{FileName: "examples.md", FileType: "md", FileContent: []byte(literal + image)}
	check := func(markdown string, ref *proto.ImageRef) {
		t.Helper()
		if ref.GetOriginalRef() == "" || base64.StdEncoding.EncodeToString(ref.GetImageData()) != png {
			t.Fatal("real image bytes or reference missing")
		}
		if markdown != literal+"![示例]("+ref.OriginalRef+")" {
			t.Fatal("literal image syntax changed or real image not replaced")
		}
	}
	response, err := client.Read(ctx, req)
	if err != nil || response.GetError() != "" || len(response.GetImageRefs()) != 1 {
		t.Fatalf("unary markdown: %v, %s, images=%d", err, response.GetError(), len(response.GetImageRefs()))
	}
	check(response.MarkdownContent, response.ImageRefs[0])
	stream, err := client.ReadStream(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	header, err := stream.Recv()
	if err != nil || header.GetMeta() == nil || header.GetMeta().GetError() != "" {
		t.Fatalf("stream header: %v, %s", err, header.GetMeta().GetError())
	}
	frame, err := stream.Recv()
	if err != nil {
		t.Fatal(err)
	}
	check(header.GetMeta().MarkdownContent, frame.GetImage())
	if _, err := stream.Recv(); err != io.EOF {
		t.Fatalf("expected exactly one streamed image, got %v", err)
	}
}

func TestReadFile(t *testing.T) {
	client := requireLiveDocReaderClient(t)
	client.SetDebug(true)

	fileContent, err := os.ReadFile("../testdata/test.md")
	if err != nil {
		t.Fatalf("Failed to read test file: %v", err)
	}

	startTime := time.Now()
	resp, err := client.Read(
		context.Background(),
		&proto.ReadRequest{
			FileContent: fileContent,
			FileName:    "test.md",
			FileType:    "md",
		},
	)
	log.Printf("INFO: Read(file) completed in %v", time.Since(startTime))

	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if resp.Error != "" {
		t.Fatalf("Read returned error: %s", resp.Error)
	}
	if strings.TrimSpace(resp.MarkdownContent) == "" {
		t.Error("Expected non-empty markdown content")
	}

	imageRefs := GetImageRefsFromResponse(resp)
	log.Printf("INFO: content_len=%d, images=%d", len(resp.MarkdownContent), len(imageRefs))
}
