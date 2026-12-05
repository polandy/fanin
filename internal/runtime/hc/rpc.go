package hc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/polandy/fanin/internal/runtime"
	"github.com/polandy/fanin/internal/safego"
)

// Generation is the hc protocol generation fanin speaks; hello refuses a core that speaks another.
const Generation = 1

// The hc API methods the adapter calls.
const (
	methodHello     = "hello"
	methodRun       = "terminal.run"
	methodGet       = "terminal.get"
	methodRead      = "terminal.read"
	methodSend      = "terminal.send"
	methodKeys      = "terminal.keys"
	methodKill      = "terminal.kill"
	methodRemove    = "terminal.rm"
	methodSubscribe = "events.subscribe"
)

const (
	jsonrpcVersion = "2.0"
	kindGeneration = "unsupported_generation"
	// subscribeID is the id of events.subscribe on its own connection, after hello's 0.
	subscribeID = 1
)

// errConnLost fails the calls still waiting on an hc connect process that ended.
var errConnLost = errors.New("hc connect ended")

// connectCmd is the one hc process a core is reached through.
func connectCmd() runtime.Cmd { return runtime.Cmd{Argv: []string{Program, "connect"}} }

// Error is hc's JSON-RPC error answer; Kind is its stable data.kind.
type Error struct {
	Code    int
	Message string
	Kind    string
	Hint    string
}

func (e *Error) Error() string {
	return fmt.Sprintf("hc answered %s (%d): %s; %s", e.Kind, e.Code, e.Message, e.Hint)
}

type request struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int64  `json:"id"`
	Method  string `json:"method"`
	Params  any    `json:"params"`
}

type answer struct {
	ID     *int64          `json:"id"`
	Method string          `json:"method"`
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
		Data    struct {
			Kind string `json:"kind"`
			Hint string `json:"hint"`
		} `json:"data"`
	} `json:"error"`
}

// outcome turns an answer into its result or its *Error.
func (a answer) outcome() (json.RawMessage, error) {
	if a.Error != nil {
		return nil, &Error{Code: a.Error.Code, Message: a.Error.Message, Kind: a.Error.Data.Kind, Hint: a.Error.Data.Hint}
	}
	return a.Result, nil
}

type helloParams struct {
	Generation int `json:"generation"`
}

type helloResult struct {
	Generation int    `json:"generation"`
	Version    string `json:"version"`
}

// session is one `hc connect` process: calls go out with an id and their answers come back by it.
type session struct {
	conn    runtime.Conn
	mu      sync.Mutex
	next    int64
	pending map[int64]chan answer
	// done closes when the process's stdout ends; err is why.
	done chan struct{}
	err  error
}

// handshake sends hello on a fresh connection and checks hc's protocol generation.
func handshake(ctx context.Context, conn runtime.Conn) (helloResult, error) {
	return checkHello(exchange(ctx, conn, 0, methodHello, helloParams{Generation: Generation}))
}

// checkHello turns hello's outcome into hc's answer or the generation mismatch.
func checkHello(raw json.RawMessage, err error) (helloResult, error) {
	if err != nil {
		var re *Error
		if errors.As(err, &re) && re.Kind == kindGeneration {
			return helloResult{}, fmt.Errorf("%w: hc does not speak protocol generation %d; run hc update or pin fanin to a matching hc: %w",
				runtime.ErrOddAnswer, Generation, err)
		}
		return helloResult{}, err
	}
	var h helloResult
	if err := decode(raw, &h); err != nil {
		return helloResult{}, fmt.Errorf("hc hello: %w", err)
	}
	if h.Generation != Generation {
		return helloResult{}, fmt.Errorf("%w: hc %s speaks protocol generation %d, fanin speaks %d; run hc update or pin fanin to a matching hc",
			runtime.ErrOddAnswer, h.Version, h.Generation, Generation)
	}
	return h, nil
}

// HelloRequest is the hello line a one-shot `hc connect` takes on stdin.
func HelloRequest() ([]byte, error) {
	b, err := json.Marshal(request{JSONRPC: jsonrpcVersion, ID: 0, Method: methodHello, Params: helloParams{Generation: Generation}})
	if err != nil {
		return nil, fmt.Errorf("hc hello: encode the request: %w", err)
	}
	return append(b, '\n'), nil
}

// CheckHello reads the answer of a one-shot `hc connect` fed HelloRequest and returns hc's version.
func CheckHello(out []byte) (string, error) {
	first, _, _ := strings.Cut(string(out), "\n")
	var a answer
	if err := decode([]byte(first), &a); err != nil {
		return "", fmt.Errorf("hc hello: %w", err)
	}
	if a.ID == nil || *a.ID != 0 {
		return "", fmt.Errorf("%w: hc hello answered another call: %s", runtime.ErrOddAnswer, cut(first))
	}
	h, err := checkHello(a.outcome())
	return h.Version, err
}

// exchange sends one request and reads the very next line as its answer; only for a connection with no reader yet.
func exchange(ctx context.Context, conn runtime.Conn, id int64, method string, params any) (json.RawMessage, error) {
	if err := send(conn, id, method, params); err != nil {
		return nil, err
	}
	select {
	case <-ctx.Done():
		return nil, fmt.Errorf("hc %s: %w", method, ctx.Err())
	case text, ok := <-conn.Lines():
		if !ok {
			return nil, fmt.Errorf("hc %s: %w before it answered", method, errConnLost)
		}
		var a answer
		if err := decode([]byte(text), &a); err != nil {
			return nil, fmt.Errorf("hc %s: %w", method, err)
		}
		if a.ID == nil || *a.ID != id {
			return nil, fmt.Errorf("%w: hc %s answered another call: %s", runtime.ErrOddAnswer, method, cut(text))
		}
		return a.outcome()
	}
}

func send(conn runtime.Conn, id int64, method string, params any) error {
	b, err := json.Marshal(request{JSONRPC: jsonrpcVersion, ID: id, Method: method, Params: params})
	if err != nil {
		return fmt.Errorf("hc %s: encode the params: %w", method, err)
	}
	if err := conn.Send(b); err != nil {
		return fmt.Errorf("hc %s: %w: %w", method, errConnLost, err)
	}
	return nil
}

// dial opens a session: hc connect, hello, then a reader that hands each answer to its call.
func (r *Runtime) dial(ctx context.Context) (*session, error) {
	conn, err := r.dialer.Dial(context.WithoutCancel(ctx), connectCmd())
	if err != nil {
		return nil, fmt.Errorf("hc connect: %w", err)
	}
	if _, err := handshake(ctx, conn); err != nil {
		r.closeConn(ctx, conn)
		return nil, err
	}
	s := &session{conn: conn, next: 1, pending: map[int64]chan answer{}, done: make(chan struct{})}
	safego.Go(context.WithoutCancel(ctx), r.logger, s.read)
	return s, nil
}

// read routes every answer to its waiting call until the process ends.
func (s *session) read(ctx context.Context) {
	for text := range s.conn.Lines() {
		var a answer
		if json.Unmarshal([]byte(text), &a) != nil || a.ID == nil {
			continue
		}
		s.mu.Lock()
		ch, ok := s.pending[*a.ID]
		delete(s.pending, *a.ID)
		s.mu.Unlock()
		if ok {
			ch <- a
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = errConnLost
	close(s.done)
}

// call sends one request on the session and waits for its answer, the session's end or ctx.
func (s *session) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	s.mu.Lock()
	if s.err != nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("hc %s: %w", method, s.err)
	}
	id := s.next
	s.next++
	ch := make(chan answer, 1)
	s.pending[id] = ch
	s.mu.Unlock()
	if err := send(s.conn, id, method, params); err != nil {
		s.forget(id)
		return nil, err
	}
	select {
	case a := <-ch:
		return a.outcome()
	case <-s.done:
		select {
		case a := <-ch:
			return a.outcome()
		default:
			return nil, fmt.Errorf("hc %s: %w before it answered", method, errConnLost)
		}
	case <-ctx.Done():
		s.forget(id)
		return nil, fmt.Errorf("hc %s: %w", method, ctx.Err())
	}
}

func (s *session) forget(id int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.pending, id)
}

// call runs one hc method on the core's shared session, dialling it first if it is not up; result may be nil.
func (r *Runtime) call(ctx context.Context, method string, params, result any) error {
	ctx, cancel := context.WithTimeout(ctx, runtime.PaneTimeout)
	defer cancel()
	s, err := r.session(ctx)
	if err != nil {
		return fmt.Errorf("hc %s: %w", method, err)
	}
	raw, err := s.call(ctx, method, params)
	if errors.Is(err, errConnLost) {
		r.drop(ctx, s)
	}
	if err != nil {
		return err
	}
	if result == nil {
		return nil
	}
	if err := decode(raw, result); err != nil {
		return fmt.Errorf("hc %s: %w", method, err)
	}
	return nil
}

// session returns the shared session, dialling a new one when there is none.
func (r *Runtime) session(ctx context.Context) (*session, error) {
	r.connMu.Lock()
	defer r.connMu.Unlock()
	if r.sess != nil {
		select {
		case <-r.sess.done:
			r.sess = nil
		default:
			return r.sess, nil
		}
	}
	s, err := r.dial(ctx)
	if err != nil {
		return nil, err
	}
	r.sess = s
	return s, nil
}

// drop closes a session whose process ended, so the next call dials anew.
func (r *Runtime) drop(ctx context.Context, s *session) {
	r.connMu.Lock()
	if r.sess == s {
		r.sess = nil
	}
	r.connMu.Unlock()
	r.closeConn(ctx, s.conn)
}

func (r *Runtime) closeConn(ctx context.Context, conn runtime.Conn) {
	if err := conn.Close(); err != nil {
		r.logger.WarnContext(ctx, "hc connect did not close", "error", err)
	}
}

// Close ends the shared hc connect process; a later call dials a new one.
func (r *Runtime) Close(ctx context.Context) {
	r.connMu.Lock()
	s := r.sess
	r.sess = nil
	r.connMu.Unlock()
	if s != nil {
		r.closeConn(ctx, s.conn)
	}
}

type subscribeParams struct {
	Terminal string `json:"terminal"`
}

// events is one terminal's subscription; its first line is the subscribe answer, the rest are notifications.
type events struct {
	lines    <-chan string
	answered bool
}

// line turns the subscribe answer into its snapshot and passes every later line as it is.
func (e *events) line(addr, text string) (string, error) {
	if e.answered {
		return text, nil
	}
	e.answered = true
	var a answer
	if err := decode([]byte(text), &a); err != nil {
		return "", fmt.Errorf("hc %s %s: %w", methodSubscribe, addr, err)
	}
	if a.ID == nil || *a.ID != subscribeID {
		return "", fmt.Errorf("%w: hc %s %s answered another call: %s", runtime.ErrOddAnswer, methodSubscribe, addr, cut(text))
	}
	snap, err := a.outcome()
	if err != nil {
		return "", fmt.Errorf("hc %s %s: %w", methodSubscribe, addr, err)
	}
	return string(snap), nil
}

// subscribe follows one terminal on its own hc connect, which then carries only notifications. The answer comes
// on the lines, so the caller's heartbeat window covers it; the process ends with ctx.
func (r *Runtime) subscribe(ctx context.Context, addr string) (*events, error) {
	conn, err := r.dialer.Dial(ctx, connectCmd())
	if err != nil {
		return nil, fmt.Errorf("hc connect: %w", err)
	}
	hctx, cancel := context.WithTimeout(ctx, runtime.PaneTimeout)
	defer cancel()
	if _, err := handshake(hctx, conn); err != nil {
		r.closeConn(ctx, conn)
		return nil, err
	}
	if err := send(conn, subscribeID, methodSubscribe, subscribeParams{Terminal: addr}); err != nil {
		r.closeConn(ctx, conn)
		return nil, err
	}
	safego.Go(ctx, r.logger, func(ctx context.Context) {
		<-ctx.Done()
		r.closeConn(context.WithoutCancel(ctx), conn)
	})
	return &events{lines: conn.Lines()}, nil
}
