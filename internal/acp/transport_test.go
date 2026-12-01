package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTransportOutOfOrderNotificationsInvalidLinesAndStderr(t *testing.T) {
	t.Parallel()

	clientIn, serverOut := io.Pipe()
	serverIn, clientOut := io.Pipe()
	stderrR, stderrW := io.Pipe()

	var notifMu sync.Mutex
	var notifications []Notification

	tr := NewTransport(clientOut, clientIn, stderrR, Options{
		OnNotification: func(n Notification) {
			notifMu.Lock()
			notifications = append(notifications, n)
			notifMu.Unlock()
		},
	})

	// Servidor NDJSON simulado: lê 2 requisições, emite stderr, JSON inválido,
	// notificação e responde em ordem INVERSA (id 2 antes de id 1).
	go func() {
		defer serverOut.Close()
		defer stderrW.Close()

		_, _ = io.WriteString(stderrW, "diagnostic log on stderr\n")

		sc := bufio.NewScanner(serverIn)
		var reqs []rpcRequest
		for len(reqs) < 2 && sc.Scan() {
			var r rpcRequest
			if err := json.Unmarshal(sc.Bytes(), &r); err == nil {
				reqs = append(reqs, r)
			}
		}

		// Linha inválida deve ser ignorada sem quebrar a sessão.
		_, _ = io.WriteString(serverOut, "{not-valid-json\n")
		// Notificação assíncrona.
		_, _ = io.WriteString(serverOut, `{"jsonrpc":"2.0","method":"session/update","params":{"status":"working"}}`+"\n")
		// Resposta fora de ordem: id 2 primeiro, depois id 1.
		_, _ = fmt.Fprintf(serverOut, `{"jsonrpc":"2.0","id":%d,"result":{"echo":"second"}}`+"\n", reqs[1].ID)
		_, _ = fmt.Fprintf(serverOut, `{"jsonrpc":"2.0","id":%d,"result":{"echo":"first"}}`+"\n", reqs[0].ID)
	}()

	var wg sync.WaitGroup
	var res1, res2 json.RawMessage
	var err1, err2 error

	wg.Add(2)
	go func() {
		defer wg.Done()
		res1, err1 = tr.Call(context.Background(), "first", nil)
	}()
	go func() {
		defer wg.Done()
		// Pequena espera para garantir id=1 antes de id=2.
		time.Sleep(10 * time.Millisecond)
		res2, err2 = tr.Call(context.Background(), "second", nil)
	}()
	wg.Wait()

	if err1 != nil || err2 != nil {
		t.Fatalf("unexpected call errors: err1=%v err2=%v", err1, err2)
	}
	if !strings.Contains(string(res1), `"first"`) {
		t.Fatalf("expected res1 to match first, got %s", string(res1))
	}
	if !strings.Contains(string(res2), `"second"`) {
		t.Fatalf("expected res2 to match second, got %s", string(res2))
	}

	_ = tr.Close()

	if tr.InvalidLines() != 1 {
		t.Fatalf("expected 1 invalid line counted, got %d", tr.InvalidLines())
	}
	if !strings.Contains(tr.Stderr(), "diagnostic log on stderr") {
		t.Fatalf("expected stderr captured separately, got %q", tr.Stderr())
	}

	notifMu.Lock()
	nCount := len(notifications)
	notifMu.Unlock()
	if nCount != 1 || notifications[0].Method != "session/update" {
		t.Fatalf("expected 1 session/update notification, got %+v", notifications)
	}
}

func TestTransportTimeoutAndLineLimit(t *testing.T) {
	t.Parallel()

	t.Run("call timeout", func(t *testing.T) {
		t.Parallel()
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		defer serverOut.Close()
		defer serverIn.Close()

		// Drena stdin sem responder para forçar timeout.
		go func() { _, _ = io.Copy(io.Discard, serverIn) }()

		tr := NewTransport(clientOut, clientIn, nil, Options{})
		defer tr.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()

		_, err := tr.Call(ctx, "slow", nil)
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected DeadlineExceeded, got %v", err)
		}
	})

	t.Run("oversized line fails safely", func(t *testing.T) {
		t.Parallel()
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		go func() {
			defer serverOut.Close()
			buf := make([]byte, 256)
			_, _ = serverIn.Read(buf)
			_, _ = io.WriteString(serverOut, strings.Repeat("x", 128)+"\n")
		}()

		tr := NewTransport(clientOut, clientIn, nil, Options{MaxLineBytes: 32})
		defer tr.Close()

		_, err := tr.Call(context.Background(), "big", nil)
		if !errors.Is(err, ErrLineTooLarge) {
			t.Fatalf("expected ErrLineTooLarge, got %v", err)
		}
	})

	t.Run("close unblocks blocked stdin and concurrent unresponsive calls", func(t *testing.T) {
		t.Parallel()
		clientIn, serverOut := io.Pipe()
		serverIn, clientOut := io.Pipe()
		defer serverOut.Close()
		defer serverIn.Close()

		// Nenhum leitor em serverIn -> Write em clientOut bloqueia imediatamente!
		tr := NewTransport(clientOut, clientIn, nil, Options{})

		const callers = 4
		var wg sync.WaitGroup
		errs := make(chan error, callers)
		for i := 0; i < callers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := tr.Call(context.Background(), "blocked", nil)
				errs <- err
			}()
		}

		time.Sleep(20 * time.Millisecond)

		doneClose := make(chan error, 1)
		go func() { doneClose <- tr.Close() }()

		select {
		case <-doneClose:
		case <-time.After(2 * time.Second):
			t.Fatal("Close deadlocked with blocked stdin and concurrent callers")
		}

		wg.Wait()
		close(errs)
		for err := range errs {
			if err == nil {
				t.Fatal("expected error for interrupted concurrent call, got nil")
			}
		}
	})
}
