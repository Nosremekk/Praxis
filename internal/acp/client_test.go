package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"testing"

	"praxis/internal/provider"
)

func TestClientInitializeAndVersionNegotiation(t *testing.T) {
	t.Parallel()

	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()

	go func() {
		defer serverOut.Close()
		sc := bufio.NewScanner(serverIn)
		if sc.Scan() {
			var req rpcRequest
			_ = json.Unmarshal(sc.Bytes(), &req)
			_, _ = fmt.Fprintf(serverOut, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":1,"agentInfo":{"name":"Mock ACP","version":"1.0"},"authMethods":[{"id":"oauth-personal","name":"Google"}]}}`+"\n", req.ID)
		}
	}()

	tr := NewTransport(clientOut, clientIn, nil, Options{})
	client := NewClient(tr)
	defer client.Close()

	res, err := client.Initialize(context.Background(), 2, ClientInfo{Name: "praxis", Version: "0.1.0-dev"})
	if err != nil {
		t.Fatalf("Initialize failed: %v", err)
	}
	if res.ProtocolVersion != 1 || res.AgentInfo.Name != "Mock ACP" || len(res.AuthMethods) != 1 {
		t.Fatalf("unexpected initialize result: %+v", res)
	}
}

func TestSpawnProcessRejectsForbiddenArgs(t *testing.T) {
	t.Parallel()

	_, err := SpawnProcess(context.Background(), "/bin/true", []string{"--dangerously-skip-permissions"}, nil, ".", Options{})
	if provider.KindOf(err) != provider.ErrKindForbiddenArg {
		t.Fatalf("expected ErrKindForbiddenArg, got %v", err)
	}
}

func TestClientRejectsUnsupportedNegotiatedVersion(t *testing.T) {
	t.Parallel()

	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()

	go func() {
		defer serverOut.Close()
		sc := bufio.NewScanner(serverIn)
		if sc.Scan() {
			var req rpcRequest
			_ = json.Unmarshal(sc.Bytes(), &req)
			_, _ = fmt.Fprintf(serverOut, `{"jsonrpc":"2.0","id":%d,"result":{"protocolVersion":99,"agentInfo":{"name":"Future ACP","version":"9.0"}}}`+"\n", req.ID)
		}
	}()

	tr := NewTransport(clientOut, clientIn, nil, Options{})
	client := NewClient(tr)
	defer client.Close()

	_, err := client.Initialize(context.Background(), 1, ClientInfo{Name: "praxis", Version: "0.1.0-dev"})
	if !errors.Is(err, ErrUnsupportedProtocolVersion) {
		t.Fatalf("expected ErrUnsupportedProtocolVersion, got %v", err)
	}
}
