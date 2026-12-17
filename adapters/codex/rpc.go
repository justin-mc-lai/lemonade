package codex

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"

	"github.com/lemonade-app/lemonade/internal/domain"
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return e.Message }

type rpcResponse struct {
	Result json.RawMessage
	Err    *rpcError
}

type rpcClient struct {
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan rpcResponse
	closed  bool
	closeCh chan struct{}

	onRequest func(method string, id json.RawMessage, params json.RawMessage)
	onNotify  func(method string, params json.RawMessage)
	onClose   func(error)
	wg        sync.WaitGroup
}

func startRPC(ctx context.Context, bin string, onRequest func(string, json.RawMessage, json.RawMessage), onNotify func(string, json.RawMessage), onClose func(error)) (*rpcClient, error) {
	if bin == "" {
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	cmd := exec.Command(bin, "app-server", "--listen", "stdio://")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	cmd.Stderr = io.Discard
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	c := &rpcClient{
		cmd: cmd, stdin: stdin, stdout: stdout, pending: map[int64]chan rpcResponse{},
		closeCh: make(chan struct{}), onRequest: onRequest, onNotify: onNotify, onClose: onClose,
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		c.readLoop()
		err := cmd.Wait()
		c.markClosed()
		if c.onClose != nil {
			c.onClose(err)
		}
	}()
	return c, nil
}

func (c *rpcClient) readLoop() {
	sc := bufio.NewScanner(c.stdout)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var msg map[string]json.RawMessage
		if json.Unmarshal(line, &msg) != nil {
			continue
		}
		if methodRaw, ok := msg["method"]; ok && len(methodRaw) > 0 && string(methodRaw) != "null" {
			var method string
			if json.Unmarshal(methodRaw, &method) != nil {
				continue
			}
			if idRaw, hasID := msg["id"]; hasID && len(idRaw) > 0 && string(idRaw) != "null" {
				if c.onRequest != nil {
					c.onRequest(method, append(json.RawMessage(nil), idRaw...), append(json.RawMessage(nil), msg["params"]...))
				}
			} else if c.onNotify != nil {
				c.onNotify(method, append(json.RawMessage(nil), msg["params"]...))
			}
			continue
		}
		idRaw, ok := msg["id"]
		if !ok {
			continue
		}
		var id int64
		if json.Unmarshal(idRaw, &id) != nil {
			continue
		}
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch == nil {
			continue
		}
		resp := rpcResponse{Result: append(json.RawMessage(nil), msg["result"]...)}
		if errRaw, ok := msg["error"]; ok && len(errRaw) > 0 && string(errRaw) != "null" {
			var re rpcError
			if json.Unmarshal(errRaw, &re) == nil {
				resp.Err = &re
			} else {
				resp.Err = &rpcError{Message: string(errRaw)}
			}
		}
		ch <- resp
	}
}

func (c *rpcClient) markClosed() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	close(c.closeCh)
	for id, ch := range c.pending {
		delete(c.pending, id)
		close(ch)
	}
	c.mu.Unlock()
}

func (c *rpcClient) writeMessage(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return domain.Err(domain.CodeAgentProtocolError)
	}
	b = append(b, '\n')
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return domain.Err(domain.CodeAgentUnavailable)
	}
	if _, err := c.stdin.Write(b); err != nil {
		return domain.Err(domain.CodeAgentUnavailable)
	}
	return nil
}

func (c *rpcClient) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return nil, domain.Err(domain.CodeAgentUnavailable)
	}
	c.nextID++
	id := c.nextID
	ch := make(chan rpcResponse, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.writeMessage(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, domain.Err(domain.CodeAgentUnavailable)
	case resp, ok := <-ch:
		if !ok {
			return nil, domain.Err(domain.CodeAgentUnavailable)
		}
		if resp.Err != nil {
			return nil, resp.Err
		}
		return resp.Result, nil
	}
}

func (c *rpcClient) Notify(method string, params any) error {
	return c.writeMessage(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *rpcClient) Respond(id json.RawMessage, result any) error {
	return c.writeMessage(map[string]any{"jsonrpc": "2.0", "id": id, "result": result})
}

func (c *rpcClient) RespondError(id json.RawMessage, code int, message string) error {
	return c.writeMessage(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
}

func (c *rpcClient) isClosed() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closed
}

func (c *rpcClient) Close() {
	c.mu.Lock()
	if !c.closed {
		_ = c.stdin.Close()
	}
	c.mu.Unlock()
	select {
	case <-c.closeCh:
		// Process exited on its own.
	case <-time.After(300 * time.Millisecond):
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
	}
	select {
	case <-c.closeCh:
	case <-time.After(2 * time.Second):
	}
	c.wg.Wait()
}

func mapRPCError(err error) error {
	if err == nil {
		return nil
	}
	var de *domain.Error
	if errors.As(err, &de) {
		return err
	}
	var re *rpcError
	if errors.As(err, &re) {
		return domain.Err(domain.CodeAgentProtocolError)
	}
	return domain.Err(domain.CodeAgentUnavailable)
}
