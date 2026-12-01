// Package acp implementa um transporte genérico JSON-RPC 2.0 sobre NDJSON (stdio)
// com correlação por ID, suporte a respostas fora de ordem, notificações, limites
// de tamanho e separação estrita entre stdout e stderr.
//
// Não contém schemas proprietários de fornecedores específicos.
package acp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

const (
	DefaultMaxLineBytes   = 256 * 1024 // 256 KiB
	DefaultMaxStderrBytes = 32 * 1024  // 32 KiB
)

var (
	ErrTransportClosed = errors.New("acp transport closed")
	ErrLineTooLarge    = errors.New("acp line exceeds max size limit")
)

// RPCError representa um objeto de erro padrão JSON-RPC 2.0.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("jsonrpc error %d: %s", e.Code, e.Message)
}

// Notification representa uma notificação JSON-RPC 2.0 sem campo ID.
type Notification struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

// Options configura limites e callbacks do transporte genérico NDJSON.
type Options struct {
	MaxLineBytes   int
	MaxStderrBytes int
	OnNotification func(Notification)
	OnInvalidLine  func(line string)
}

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcIncoming struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      *int64          `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

type callResult struct {
	result json.RawMessage
	err    error
}

// Transport gerencia comunicação JSON-RPC 2.0 sobre pares de streams NDJSON.
type Transport struct {
	stdin          io.WriteCloser
	stdout         io.Reader
	stderr         io.Reader
	maxLineBytes   int
	maxStderrBytes int
	onNotification func(Notification)
	onInvalidLine  func(string)

	nextID       atomic.Int64
	invalidCount atomic.Int64

	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[int64]chan callResult
	closed  bool
	readErr error

	stderrMu  sync.Mutex
	stderrBuf bytes.Buffer

	done   chan struct{}
	wg     sync.WaitGroup
	closer sync.Once
}

// NewTransport inicia os loops de leitura de stdout (NDJSON) e stderr (diagnóstico isolado).
func NewTransport(stdin io.WriteCloser, stdout, stderr io.Reader, opts Options) *Transport {
	if opts.MaxLineBytes <= 0 {
		opts.MaxLineBytes = DefaultMaxLineBytes
	}
	if opts.MaxStderrBytes <= 0 {
		opts.MaxStderrBytes = DefaultMaxStderrBytes
	}

	t := &Transport{
		stdin:          stdin,
		stdout:         stdout,
		stderr:         stderr,
		maxLineBytes:   opts.MaxLineBytes,
		maxStderrBytes: opts.MaxStderrBytes,
		onNotification: opts.OnNotification,
		onInvalidLine:  opts.OnInvalidLine,
		pending:        make(map[int64]chan callResult),
		done:           make(chan struct{}),
	}

	if stdout != nil {
		t.wg.Add(1)
		go t.readStdoutLoop(stdout)
	}
	if stderr != nil {
		t.wg.Add(1)
		go t.readStderrLoop(stderr)
	}

	return t
}

// Call envia uma requisição JSON-RPC 2.0 e aguarda a resposta correlacionada pelo ID,
// respeitando respostas fora de ordem, cancelamento e timeout do contexto.
func (t *Transport) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	id := t.nextID.Add(1)
	ch := make(chan callResult, 1)

	t.mu.Lock()
	if t.closed {
		t.mu.Unlock()
		return nil, ErrTransportClosed
	}
	t.pending[id] = ch
	t.mu.Unlock()

	payload, err := json.Marshal(rpcRequest{
		JSONRPC: "2.0",
		ID:      id,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		t.removePending(id)
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	payload = append(payload, '\n')

	t.writeMu.Lock()
	_, writeErr := t.stdin.Write(payload)
	t.writeMu.Unlock()
	if writeErr != nil {
		t.removePending(id)
		return nil, fmt.Errorf("write request: %w", writeErr)
	}

	select {
	case res := <-ch:
		return res.result, res.err
	case <-ctx.Done():
		t.removePending(id)
		return nil, ctx.Err()
	case <-t.done:
		t.removePending(id)
		t.mu.Lock()
		rErr := t.readErr
		t.mu.Unlock()
		if rErr != nil {
			return nil, rErr
		}
		return nil, ErrTransportClosed
	}
}

// InvalidLines retorna a quantidade de linhas malformadas ignoradas no fluxo stdout.
func (t *Transport) InvalidLines() int64 {
	return t.invalidCount.Load()
}

// Stderr retorna o conteúdo de diagnóstico capturado separadamente em stderr.
func (t *Transport) Stderr() string {
	t.stderrMu.Lock()
	defer t.stderrMu.Unlock()
	return t.stderrBuf.String()
}

// Close encerra o transporte, fecha stdin e desbloqueia chamadas pendentes.
func (t *Transport) Close() error {
	var closeErr error
	t.closer.Do(func() {
		t.mu.Lock()
		t.closed = true
		for id, ch := range t.pending {
			ch <- callResult{err: ErrTransportClosed}
			delete(t.pending, id)
		}
		t.mu.Unlock()

		close(t.done)
		if t.stdin != nil {
			closeErr = t.stdin.Close()
		}
		if c, ok := t.stdout.(io.Closer); ok {
			_ = c.Close()
		}
		if c, ok := t.stderr.(io.Closer); ok {
			_ = c.Close()
		}
	})
	t.wg.Wait()
	return closeErr
}

func (t *Transport) removePending(id int64) {
	t.mu.Lock()
	delete(t.pending, id)
	t.mu.Unlock()
}

func (t *Transport) failAllPending(err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.readErr == nil {
		t.readErr = err
	}
	t.closed = true
	for id, ch := range t.pending {
		ch <- callResult{err: err}
		delete(t.pending, id)
	}
}

func (t *Transport) readStdoutLoop(r io.Reader) {
	defer t.wg.Done()

	reader := bufio.NewReader(r)
	for {
		line, err := readLineLimited(reader, t.maxLineBytes)
		if err != nil {
			if errors.Is(err, io.EOF) {
				t.failAllPending(ErrTransportClosed)
				return
			}
			t.failAllPending(err)
			return
		}

		trimmed := bytes.TrimSpace(line)
		if len(trimmed) == 0 {
			continue
		}

		var msg rpcIncoming
		if err := json.Unmarshal(trimmed, &msg); err != nil {
			t.invalidCount.Add(1)
			if t.onInvalidLine != nil {
				t.onInvalidLine(string(trimmed))
			}
			continue
		}

		if msg.ID != nil {
			t.mu.Lock()
			ch, ok := t.pending[*msg.ID]
			if ok {
				delete(t.pending, *msg.ID)
			}
			t.mu.Unlock()
			if ok {
				if msg.Error != nil {
					ch <- callResult{err: msg.Error}
				} else {
					ch <- callResult{result: msg.Result}
				}
			}
			continue
		}

		if msg.Method != "" && t.onNotification != nil {
			t.onNotification(Notification{
				Method: msg.Method,
				Params: msg.Params,
			})
		}
	}
}

func (t *Transport) readStderrLoop(r io.Reader) {
	defer t.wg.Done()
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			t.stderrMu.Lock()
			remaining := t.maxStderrBytes - t.stderrBuf.Len()
			if remaining > 0 {
				if n > remaining {
					n = remaining
				}
				_, _ = t.stderrBuf.Write(buf[:n])
			}
			t.stderrMu.Unlock()
		}
		if err != nil {
			return
		}
	}
}

func readLineLimited(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var line []byte
	for {
		frag, isPrefix, err := r.ReadLine()
		if err != nil {
			if errors.Is(err, io.EOF) && len(line) > 0 {
				return line, nil
			}
			return nil, err
		}
		if len(line)+len(frag) > maxBytes {
			return nil, fmt.Errorf("%w: max %d bytes", ErrLineTooLarge, maxBytes)
		}
		line = append(line, frag...)
		if !isPrefix {
			return line, nil
		}
	}
}
