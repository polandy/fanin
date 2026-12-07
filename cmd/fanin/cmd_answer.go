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
	"[--text TEXT] <option number or text>"

func init() {
	register(Command{
		Name: "answer",
		Summary: "answer the open question of a task (--question is required when it has several): answer <task> [--question ID] [--revision N] " +
			"[--text TEXT] <option number or text>",
		Run: runAnswer,
	})
}

// runAnswer answers a task's open question; --question and --revision refuse a stale one (SCENARIOS OA-9).
func runAnswer(ctx context.Context, g Globals, out cli.Output, args []string) error {
	if len(args) < 2 || strings.HasPrefix(args[0], "-") {
		return cli.Usagef(answerUsage)
	}
	id := args[0]
	fs := flag.NewFlagSet("answer", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var req wire.AnswerRequest
	fs.StringVar(&req.QuestionID, "question", "", "id of the question the answer is for")
	fs.StringVar(&req.Text, "text", "", "text to type into the dialog's free-text option")
	fs.Int64Var(&req.Revision, "revision", 0, "task revision the question was read at")
	if err := fs.Parse(args[1:]); err != nil {
		return cli.Usagef("%v; %s", err, answerUsage)
	}
	if fs.NArg() == 0 && req.Text == "" {
		return cli.Usagef(answerUsage)
	}
	req.Answer = strings.Join(fs.Args(), " ")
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
