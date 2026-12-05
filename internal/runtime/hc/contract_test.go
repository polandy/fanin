package hc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/clock"
	"github.com/polandy/fanin/internal/runtime"
)

// recorded is one recorded request and the lines hc answered it with.
type recorded struct {
	request wireCall
	answers []string
}

type wireCall struct {
	ID     int64           `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// loadTranscript reads a recorded `hc connect` session: "> request" and "< answer" lines. An answer with an id
// belongs to that request; a notification belongs to the request before it.
func loadTranscript(t *testing.T, name string) []recorded {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	var calls []recorded
	byID := map[int64]int{}
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		dir, text, ok := strings.Cut(l, " ")
		if !ok {
			t.Fatalf("%s: line %q has no direction", name, l)
		}
		switch dir {
		case ">":
			var c wireCall
			if err := json.Unmarshal([]byte(text), &c); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			byID[c.ID] = len(calls)
			calls = append(calls, recorded{request: c})
		case "<":
			var a answer
			if err := json.Unmarshal([]byte(text), &a); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			i := len(calls) - 1
			if a.ID != nil {
				i = byID[*a.ID]
			}
			calls[i].answers = append(calls[i].answers, text)
		default:
			t.Fatalf("%s: direction %q", name, dir)
		}
	}
	return calls
}

// replay is a Dialer whose one connection plays a transcript back: each request must equal the next recorded one
// but for its id, and gets the recorded answer with its own id.
type replay struct {
	t     *testing.T
	calls []recorded
	// ignoreHelloParams lets a hello with other params take the recorded answer.
	ignoreHelloParams bool
}

func (rp *replay) Dial(ctx context.Context, cmd runtime.Cmd) (runtime.Conn, error) {
	if diff := cmp.Diff([]string{Program, "connect"}, cmd.Argv); diff != "" {
		rp.t.Errorf("dial argv (-want +got):\n%s", diff)
	}
	return &replayConn{rp: rp, out: make(chan string, len(rp.calls)*2)}, nil
}

type replayConn struct {
	rp   *replay
	mu   sync.Mutex
	next int
	out  chan string
	shut bool
}

func (c *replayConn) Send(line []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.rp.t
	if c.next >= len(c.rp.calls) {
		t.Errorf("request past the transcript: %s", line)
		return errors.New("replay: transcript ended")
	}
	rec := c.rp.calls[c.next]
	c.next++
	var got wireCall
	if err := json.Unmarshal(line, &got); err != nil {
		t.Errorf("request %s: %v", line, err)
		return err
	}
	if got.Method != rec.request.Method {
		t.Errorf("request %d: method %s, recorded %s", c.next, got.Method, rec.request.Method)
	} else if !(c.rp.ignoreHelloParams && got.Method == methodHello) {
		if diff := cmp.Diff(jsonValue(t, rec.request.Params), jsonValue(t, got.Params)); diff != "" {
			t.Errorf("%s params (-recorded +sent):\n%s", got.Method, diff)
		}
	}
	for _, a := range rec.answers {
		c.out <- withID(t, a, rec.request.ID, got.ID)
	}
	return nil
}

func (c *replayConn) Lines() <-chan string { return c.out }

func (c *replayConn) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.shut {
		c.shut = true
		close(c.out)
	}
	return nil
}

func jsonValue(t *testing.T, raw json.RawMessage) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatalf("params %s: %v", raw, err)
	}
	return v
}

// withID moves a recorded answer to the id the adapter used; notifications carry none.
func withID(t *testing.T, text string, from, to int64) string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(text), &m); err != nil {
		t.Fatalf("answer %s: %v", text, err)
	}
	if _, ok := m["id"]; !ok {
		return text
	}
	if string(m["id"]) != fmt.Sprint(from) {
		t.Fatalf("answer %s is not for id %d", text, from)
	}
	m["id"] = json.RawMessage(fmt.Sprint(to))
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func contractRuntime(dialer runtime.Dialer) *Runtime {
	return New(dialer, clock.NewManual(time.Unix(0, 0)), slog.New(slog.NewTextHandler(io.Discard, nil)), DefaultConfig())
}

// The names the recordings used.
const (
	recTerminal = "fanin-contract"
	recEvents   = "fanin-contract-ev"
)

func TestContractCalls(t *testing.T) {
	t.Run("HC-22_recorded_hc_0.1.22_calls_replay", func(t *testing.T) {
		r := contractRuntime(&replay{t: t, calls: loadTranscript(t, "connect-calls-0.1.22.txt")})
		defer r.Close(t.Context())
		ctx := t.Context()
		run := runParams{Argv: []string{"cat"}, Name: recTerminal, Cwd: "/tmp", NoParent: true, NoNotify: true,
			Labels: map[string]string{LabelRun: "R-1", LabelTask: "T-1", LabelProject: "p"}}
		var ran runAnswer
		if err := r.call(ctx, methodRun, run, &ran); err != nil || ran.Address != "t1by" || ran.State != StateLive {
			t.Errorf("run = %+v, %v; want t1by live", ran, err)
		}
		run.Labels = nil
		wantKind(t, r.call(ctx, methodRun, run, nil), kindNameTaken)
		var got terminal
		if err := r.call(ctx, methodGet, terminalParams{Terminal: recTerminal}, &got); err != nil ||
			got.Address != "t1by" || got.State != StateLive || got.Labels[LabelRun] != "R-1" {
			t.Errorf("get = %+v, %v; want t1by live of R-1", got, err)
		}
		if err := r.call(ctx, methodSend, sendParams{Terminal: recTerminal, Text: "hello"}, nil); err != nil {
			t.Errorf("send: %v", err)
		}
		if err := r.call(ctx, methodGet, terminalParams{Terminal: recTerminal}, &got); err != nil {
			t.Errorf("get: %v", err)
		}
		if err := r.call(ctx, methodKeys, keysParams{Terminal: recTerminal, Keys: []string{KeyEnter}}, nil); err != nil {
			t.Errorf("keys: %v", err)
		}
		var read readResult
		if err := r.call(ctx, methodRead, readParams{Terminal: recTerminal, Lines: 5}, &read); err != nil ||
			read.Text != "hello\nhello" {
			t.Errorf("read = %q, %v", read.Text, err)
		}
		wantKind(t, r.call(ctx, methodGet, terminalParams{Terminal: "nope-xyz"}, nil), kindNotFound)
		err := r.call(ctx, methodKeys, keysParams{Terminal: recTerminal, Keys: []string{"bogus-key"}}, nil)
		wantKind(t, err, kindInvalidParams)
		if err := r.call(ctx, "machine.list", struct{}{}, nil); err != nil {
			t.Errorf("machine.list: %v", err)
		}
		wantKind(t, r.call(ctx, methodRemove, terminalParams{Terminal: recTerminal}, nil), "live")
		if err := r.call(ctx, methodKill, terminalParams{Terminal: recTerminal}, nil); err != nil {
			t.Errorf("kill: %v", err)
		}
		if err := r.call(ctx, methodRemove, terminalParams{Terminal: recTerminal}, nil); err != nil {
			t.Errorf("rm: %v", err)
		}
		wantKind(t, r.call(ctx, methodSend, sendParams{Terminal: recTerminal, Text: "x"}, nil), kindNotFound)
	})
}

func TestContractHello(t *testing.T) {
	t.Run("HC-22_a_core_of_another_generation_is_refused", func(t *testing.T) {
		calls := loadTranscript(t, "connect-calls-0.1.22.txt")
		refusal := calls[len(calls)-1]
		if refusal.request.Method != methodHello {
			t.Fatalf("last recorded call is %s, want the hello of another generation", refusal.request.Method)
		}
		r := contractRuntime(&replay{t: t, calls: []recorded{refusal}, ignoreHelloParams: true})
		err := r.call(t.Context(), methodGet, terminalParams{Terminal: recTerminal}, nil)
		if !errors.Is(err, runtime.ErrOddAnswer) || !strings.Contains(err.Error(), "hc update") {
			t.Errorf("call = %v, want ErrOddAnswer naming hc update", err)
		}
	})
}

func TestContractEvents(t *testing.T) {
	t.Run("HC-22_recorded_subscription_replays_to_gone", func(t *testing.T) {
		r := contractRuntime(&replay{t: t, calls: loadTranscript(t, "connect-events-0.1.22.txt")})
		ev, err := r.subscribe(t.Context(), recEvents)
		if err != nil {
			t.Fatal(err)
		}
		var kinds []lineKind
		for range 4 {
			text, err := ev.line(recEvents, <-ev.lines)
			if err != nil {
				t.Fatal(err)
			}
			l, err := parse(text)
			if err != nil {
				t.Fatal(err)
			}
			kinds = append(kinds, l.kind)
		}
		if diff := cmp.Diff([]lineKind{lineStatus, lineOther, lineGone, lineGone}, kinds); diff != "" {
			t.Errorf("line kinds (-want +got):\n%s", diff)
		}
	})
	t.Run("HC-22_subscription_to_a_removed_terminal_is_not_found", func(t *testing.T) {
		r := contractRuntime(&replay{t: t, calls: loadTranscript(t, "connect-gone-0.1.22.txt")})
		ev, err := r.subscribe(t.Context(), recEvents)
		if err != nil {
			t.Fatal(err)
		}
		_, err = ev.line(recEvents, <-ev.lines)
		wantKind(t, err, kindNotFound)
	})
}

func wantKind(t *testing.T, err error, kind string) {
	t.Helper()
	var he *Error
	if !errors.As(err, &he) || he.Kind != kind {
		t.Errorf("err = %v, want hc's %s", err, kind)
	}
}
