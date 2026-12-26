package faninmcp

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tool names of the worker server.
const (
	ToolReport   = "fanin_report"
	ToolProgress = "fanin_progress"
	ToolVerify   = "fanin_verify"
	ToolAsk      = "fanin_ask"
	ToolDecide   = "fanin_decide"
	ToolReserve  = "fanin_reserve"
	ToolPRImages = "fanin_pr_images"
	ToolPush     = "fanin_push"
)

// ServerName is the implementation name the worker server announces.
const ServerName = "fanin-worker"

const (
	kindProperty   = "kind"
	reasonProperty = "reason"
)

// NewServer returns the worker MCP server whose tools forward to c; a failed call is a tool error, never a success.
func NewServer(c *Client, version string) (*mcp.Server, error) {
	reportSchema, err := ReportSchema()
	if err != nil {
		return nil, err
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: ServerName, Version: version}, nil)
	RejectUnknownArguments(srv)
	mcp.AddTool(srv, WriteTool(&mcp.Tool{
		Name: ToolReport,
		Description: "Report this run's result to fanin once the work is done or cannot go on. Each kind needs one " +
			"field: done_pr a pr number, pushed and committed a branch, issue an issue number, nothing and " +
			"blocked a text, file the path of an .html or .md result file (an analysis's only result). Report done_pr once, when the PR exists; later pushes to it need no report.",
		InputSchema: reportSchema,
	}, "Report the run result", false, true), func(ctx context.Context, _ *mcp.CallToolRequest, in Report) (*mcp.CallToolResult, any, error) {
		if err := c.Report(ctx, in); err != nil {
			return fail(ToolReport, c.BaseURL(), err), nil, nil
		}
		return text("reported " + string(in.Kind)), nil, nil
	})
	mcp.AddTool(srv, WriteTool(&mcp.Tool{
		Name: ToolProgress,
		Description: "Tell fanin the run is still working, with a short note. Call it only while you wait on a long " +
			"background job (a build, a CI run, a review); a run with no heartbeat or result counts as stalled. Do not " +
			"call it while you are working in the foreground.",
	}, "Report progress", false, true), func(ctx context.Context, _ *mcp.CallToolRequest, in Progress) (*mcp.CallToolResult, any, error) {
		if err := c.Progress(ctx, in); err != nil {
			return fail(ToolProgress, c.BaseURL(), err), nil, nil
		}
		return text("progress noted"), nil, nil
	})
	mcp.AddTool(srv, WriteTool(&mcp.Tool{
		Name: ToolVerify,
		Description: "Run the project's fast verification steps (lint, unit tests) in this run's worktree through " +
			"fanin and wait for the answer: pass, or the failing step with the end of its log. Use it instead of " +
			"starting the checks in a background shell; it may take minutes. It checks the worktree " +
			"as it is, committed or not. The full end-to-end suite stays with the forge CI. When it answers " +
			"that the project has no verify steps, run the repo's local CI yourself.",
	}, "Run the project checks", false, true), func(ctx context.Context, _ *mcp.CallToolRequest, _ Verify) (*mcp.CallToolResult, any, error) {
		res, err := c.Verify(ctx)
		if err != nil {
			return fail(ToolVerify, c.BaseURL(), err), nil, nil
		}
		return text(res.Text()), nil, nil
	})
	mcp.AddTool(srv, WriteTool(&mcp.Tool{
		Name: ToolAsk,
		Description: "Ask the owner and wait for the answer; it may take hours. Only for a question of an owner-only " +
			"class: " + NonRoutineText() + "; name it in class (" + NonRoutineKeys() + "). Any other question you " +
			"decide yourself with fanin_decide; fanin_ask opens no question for it. " +
			"Give 2 to 4 options and the number of the one you recommend. Use it instead of asking in your reply " +
			"text. The answer is the picked option, the owner's free text when allow_text is true, or a note " +
			"that fanin closed the question; then decide yourself or report blocked.",
	}, "Ask the owner a decision", false, false), func(ctx context.Context, _ *mcp.CallToolRequest, in Ask) (*mcp.CallToolResult, any, error) {
		res, err := c.Ask(ctx, in)
		if err != nil {
			return fail(ToolAsk, c.BaseURL(), err), nil, nil
		}
		return text(res.Text()), nil, nil
	})
	mcp.AddTool(srv, WriteTool(&mcp.Tool{
		Name: ToolDecide,
		Description: "Record a routine question you decided yourself with your own recommendation, and go on without " +
			"waiting; write it into the spec of your PR, whose merge confirms it. Give 2 to 4 options, the number you took and a one-line why. " +
			"Decide every question yourself except: " + NonRoutineText() + "; those use fanin_ask. Set important for " +
			"scope, a spec contradiction, costly rework, an incompatible API or schema change or no clear recommendation.",
	}, "Record a routine decision", false, false), func(ctx context.Context, _ *mcp.CallToolRequest, in Decide) (*mcp.CallToolResult, any, error) {
		res, err := c.Decide(ctx, in)
		if err != nil {
			return fail(ToolDecide, c.BaseURL(), err), nil, nil
		}
		return text(res.Text()), nil, nil
	})
	mcp.AddTool(srv, WriteTool(&mcp.Tool{
		Name: ToolReserve,
		Description: "Reserve the next number of a numbered series (a migration, an ADR) for this task. Use it " +
			"whenever you add a file of a series the prompt lists, never derive the number from your checkout: " +
			"fanind hands each task its own number, so parallel PRs never take the same one. Calling again returns the " +
			"same number; further: true gives another one, for a second file of the series.",
	}, "Reserve a series number", false, false), func(ctx context.Context, _ *mcp.CallToolRequest, in Reserve) (*mcp.CallToolResult, any, error) {
		res, err := c.Reserve(ctx, in)
		if err != nil {
			return fail(ToolReserve, c.BaseURL(), err), nil, nil
		}
		return text(res.Text()), nil, nil
	})
	mcp.AddTool(srv, WriteTool(&mcp.Tool{
		Name: ToolPRImages,
		Description: "Host images for your PR body (screenshots, rendered crops) without a git push: give the PR " +
			"number and 1 to 10 .png or .jpg files inside your worktree, at most 2 MiB each. fanind pushes them " +
			"to the branch assets/pr-<n>-<slug> with its own forge login and answers one Markdown image line per " +
			"file for the PR body. Never push an assets branch yourself, and never commit the images.",
	}, "Host PR images", false, false), func(ctx context.Context, _ *mcp.CallToolRequest, in PRImages) (*mcp.CallToolResult, any, error) {
		res, err := c.PRImages(ctx, in)
		if err != nil {
			return fail(ToolPRImages, c.BaseURL(), err), nil, nil
		}
		return text(res.Text()), nil, nil
	})
	mcp.AddTool(srv, WriteTool(&mcp.Tool{
		Name: ToolPush,
		Description: "Push your branch and open or reuse its PR through fanind, with fanind's own forge login. " +
			"Required on a remote host, where git push and gh are denied; a local run may use it too. Name your " +
			"own branch; give title and body for the PR the first push opens. The push is never forced: commit " +
			"on top instead of rewriting the branch. Call it again after each fix commit; it reuses the PR. To " +
			"correct the PR text (a dead link, a missing section), call it with the whole new body (and title): it " +
			"replaces the text of your open PR and needs no new commit; without a body the PR text stays.",
	}, "Push the branch and open its PR", false, true), func(ctx context.Context, _ *mcp.CallToolRequest, in Push) (*mcp.CallToolResult, any, error) {
		res, err := c.Push(ctx, in)
		if err != nil {
			return fail(ToolPush, c.BaseURL(), err), nil, nil
		}
		return text(res.Text()), nil, nil
	})
	return srv, nil
}

// fail names the tool and the cause; a connection failure also names the daemon URL.
func fail(tool, baseURL string, err error) *mcp.CallToolResult {
	var apiErr *Error
	msg := fmt.Sprintf("%s: %v", tool, err)
	if !errors.As(err, &apiErr) && !errors.Is(err, ErrPRImage) && !errors.Is(err, ErrPushRefused) {
		msg = fmt.Sprintf("%s: cannot reach fanind at %s: %v; check $%s; fanind restarts for deploys, so wait a minute and call the tool again before you write %s in the run directory",
			tool, baseURL, err, EnvURL, ResultFileName)
	}
	res := text(msg)
	res.IsError = true
	return res
}

func text(s string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: s}}}
}

// ReportSchema returns the JSON Schema of a Report, with the kinds and reasons as enums.
func ReportSchema() (*jsonschema.Schema, error) { return schemaWithKinds[Report]() }

// ResultFileSchema returns the JSON Schema of result.json, with the kinds and reasons as enums.
func ResultFileSchema() (*jsonschema.Schema, error) { return schemaWithKinds[ResultFile]() }

func schemaWithKinds[T any]() (*jsonschema.Schema, error) {
	s, err := jsonschema.For[T](nil)
	if err != nil {
		return nil, fmt.Errorf("faninmcp: schema of %T: %w", *new(T), err)
	}
	kind, ok := s.Properties[kindProperty]
	if !ok {
		return nil, fmt.Errorf("faninmcp: schema of %T has no %q property", *new(T), kindProperty)
	}
	for _, k := range Kinds {
		kind.Enum = append(kind.Enum, string(k))
	}
	reason, ok := s.Properties[reasonProperty]
	if !ok {
		return nil, fmt.Errorf("faninmcp: schema of %T has no %q property", *new(T), reasonProperty)
	}
	for _, r := range Reasons {
		reason.Enum = append(reason.Enum, string(r))
	}
	return s, nil
}
