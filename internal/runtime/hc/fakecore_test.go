package hc_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/runtime/hc"
	"github.com/polandy/fanin/internal/runtime/testutil"
	"github.com/polandy/fanin/internal/safego"
)

// The JSON-RPC error codes hc answers with.
const (
	codeInvalidParams = -32602
	codeServer        = -32000
)

// rpc is the runner argv the fake core records for one call: the method and its params as canonical JSON.
func rpc(method string, params map[string]any) []string {
	b, err := json.Marshal(params)
	if err != nil {
		panic(err)
	}
	return []string{method, string(b)}
}

type obj = map[string]any

// fakeCore is the hc core behind every Dial. A call is answered from the recording runner, keyed by rpc; a read's
// Stdout is the screen text, a Reply's stderr {error: {kind}} becomes hc's error answer and a Reply.Err ends the
// connection. A subscription is
// handed to the test as a stream: its first line is the subscribe answer, the rest go out as they are.
type fakeCore struct {
	runner *testutil.RecordingRunner
	opens  chan *stream
	mu     sync.Mutex
	// dialErr fails every Dial while set.
	dialErr error
	dials   int
}

func (c *fakeCore) Dial(ctx context.Context, cmd runtime.Cmd) (runtime.Conn, error) {
	c.mu.Lock()
	c.dials++
	err := c.dialErr
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	if got := fmt.Sprint(cmd.Argv); got != fmt.Sprint([]string{hc.Program, "connect"}) {
		return nil, fmt.Errorf("fake core: dial %s, want hc connect", got)
	}
	ctx, cancel := context.WithCancel(ctx)
	fc := &fakeConn{in: make(chan []byte), out: make(chan string), cancel: cancel, done: ctx.Done()}
	safego.Go(ctx, logger, func(ctx context.Context) { c.serve(ctx, fc) })
	return fc, nil
}

// dialCount is how many connections the adapter opened.
func (c *fakeCore) dialCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dials
}

type wireRequest struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

func (c *fakeCore) serve(ctx context.Context, fc *fakeConn) {
	var wg sync.WaitGroup
	defer func() {
		wg.Wait()
		close(fc.out)
	}()
	for {
		var b []byte
		select {
		case <-ctx.Done():
			return
		case b = <-fc.in:
		}
		var req wireRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return
		}
		switch req.Method {
		case "hello":
			fc.write(ctx, answerLine(req.ID, `{"generation":1,"version":"0.1.22"}`))
			continue
		case "events.subscribe":
			c.subscribe(ctx, fc, req)
			return
		}
		wg.Add(1)
		safego.Go(ctx, logger, func(ctx context.Context) {
			defer wg.Done()
			if !c.call(ctx, fc, req) {
				fc.cancel()
			}
		})
	}
}

// call answers one request from the runner; false ends the connection.
func (c *fakeCore) call(ctx context.Context, fc *fakeConn, req wireRequest) bool {
	var params any
	if err := json.Unmarshal(req.Params, &params); err != nil {
		return false
	}
	canon, err := json.Marshal(params)
	if err != nil {
		return false
	}
	res, err := c.runner.Run(ctx, runtime.Cmd{Argv: []string{req.Method, string(canon)}, Timeout: runtime.PaneTimeout})
	var ee *runtime.ExitError
	switch {
	case errors.As(err, &ee):
		fc.write(ctx, errorLine(req.ID, ee.StderrTail))
	case err != nil:
		return false
	default:
		result := string(res.Stdout)
		switch {
		case req.Method == "terminal.read":
			result = readResult(result)
		case result == "":
			result = "{}"
		}
		fc.write(ctx, answerLine(req.ID, result))
	}
	return true
}

func (c *fakeCore) subscribe(ctx context.Context, fc *fakeConn, req wireRequest) {
	var p struct {
		Terminal string `json:"terminal"`
	}
	if err := json.Unmarshal(req.Params, &p); err != nil {
		return
	}
	s := &stream{terminal: p.Terminal, lines: make(chan string), sent: make(chan struct{}), answer: make(chan error)}
	select {
	case c.opens <- s:
	case <-ctx.Done():
		return
	}
	if err := <-s.answer; err != nil {
		fc.write(ctx, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":%d,"message":%q,"data":{"kind":"unavailable","hint":"retry"}}}`,
			req.ID, codeServer, err.Error()))
		return
	}
	first := true
	for {
		select {
		case <-ctx.Done():
			return
		case l, ok := <-s.lines:
			if !ok {
				return
			}
			if first {
				l, first = answerLine(req.ID, l), false
			}
			if !fc.write(ctx, l) {
				return
			}
			s.sent <- struct{}{}
		}
	}
}

// readResult is terminal.read's answer for a screen of text.
func readResult(text string) string {
	b, err := json.Marshal(obj{"complete": true, "how": "screen", "text": text})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func answerLine(id int64, result string) string {
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"result":%s}`, id, result)
}

// errorLine turns the CLI's {error: {kind, message, hint}} stderr into hc's JSON-RPC error answer.
func errorLine(id int64, stderr string) string {
	var e struct {
		Error struct {
			Kind    string `json:"kind"`
			Message string `json:"message"`
			Hint    string `json:"hint"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(stderr), &e) != nil {
		return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":%d,"message":%q}}`, id, codeServer, stderr)
	}
	code := codeServer
	if e.Error.Kind == "invalid_params" {
		code = codeInvalidParams
	}
	return fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"error":{"code":%d,"message":%q,"data":{"kind":%q,"hint":%q}}}`,
		id, code, e.Error.Message, e.Error.Kind, e.Error.Hint)
}

// fakeConn is one dialled fake hc connect.
type fakeConn struct {
	in     chan []byte
	out    chan string
	cancel context.CancelFunc
	done   <-chan struct{}
}

func (fc *fakeConn) Send(line []byte) error {
	select {
	case fc.in <- line:
		return nil
	case <-fc.done:
		return errors.New("fake hc connect: closed")
	}
}

func (fc *fakeConn) Lines() <-chan string { return fc.out }

func (fc *fakeConn) Close() error {
	fc.cancel()
	return nil
}

// write hands line to the adapter; false when the connection ended first.
func (fc *fakeConn) write(ctx context.Context, line string) bool {
	select {
	case fc.out <- line:
		return true
	case <-ctx.Done():
		return false
	}
}
