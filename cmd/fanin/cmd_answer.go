package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/cli"
)

const answerUsage = "answer needs a task and an answer: fanin answer <task> [--question ID] [--revision N] " +
	"[--text TEXT] [--note TEXT] <option number or text>"

func init() {
	register(Command{
		Name: "answer",
		Summary: "answer the open question of a task (--question is required when it has several): answer <task> [--question ID] [--revision N] " +
			"[--text TEXT] [--note TEXT] <option number or text>",
		Run: runAnswer,
	})
}

// answerFlags are the flags of answer, filling req, with the value of --note.
func answerFlags(req *wire.AnswerRequest) (fs *flag.FlagSet, note *string) {
	fs = flag.NewFlagSet("answer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.StringVar(&req.QuestionID, "question", "", "id of the question the answer is for")
	fs.StringVar(&req.Text, "text", "",
		"text for a free-text option: a dialog's, or the note of a gated question's Send it back")
	fs.Int64Var(&req.Revision, "revision", 0, "task revision the question was read at")
	return fs, fs.String("note", "", noteFlagHelp)
}

// runAnswer answers a task's open question; --question and --revision refuse a stale one (SCENARIOS OA-9).
func runAnswer(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) < 2 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef(answerUsage)
	}
	id := args[0]
	var req wire.AnswerRequest
	fs, note := answerFlags(&req)
	// Flags are accepted in any position: parse, take the leading positionals, parse the rest.
	var words []string
	rest := args[1:]
	for {
		if err := fs.Parse(rest); err != nil {
			return cli.Usagef("%v; %s", err, answerUsage)
		}
		rest = fs.Args()
		if len(rest) == 0 {
			break
		}
		n := 0
		for n < len(rest) && !strings.HasPrefix(rest[n], "-") {
			n++
		}
		if n == 0 { // only after a "--" terminator or a lone "-"
			return cli.Usagef("unexpected %q after the answer; %s", rest[0], answerUsage)
		}
		words = append(words, rest[:n]...)
		rest = rest[n:]
	}
	if len(words) == 0 && req.Text == "" {
		return cli.Usagef(answerUsage)
	}
	req.Answer = strings.Join(words, " ")
	given := false
	fs.Visit(func(f *flag.Flag) { given = given || f.Name == "note" })
	if given {
		if strings.TrimSpace(*note) == "" {
			return cli.Usagef("--note is empty; give the text for the next run or leave --note out")
		}
		req.Note = note
	}
	c, err := daemonClient(g, "answer")
	if err != nil {
		return err
	}
	ack, err := c.Answer(ctx, id, req)
	if err != nil {
		return fmt.Errorf("answer %s: %w", id, err)
	}
	out.Println(id + ": " + ack.Detail)
	return nil
}
