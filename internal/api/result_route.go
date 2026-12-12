package api

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/store"
)

// resultCSP lets a result file load nothing but inline style and embedded images: no script of any kind, no
// network, no framing, and a sandbox that gives the page an origin of its own (SCENARIOS AF-1).
const resultCSP = "sandbox; default-src 'none'; style-src 'unsafe-inline'; img-src data:; font-src data:; " +
	"frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

const resultContentType = "text/html; charset=utf-8"

func init() { RegisterBuiltin(registerResult) }

func registerResult(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/result", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			if msg := checkTaskID(id); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
				return
			}
			f, err := s.Source().TaskFile(r.Context(), model.TaskID(id))
			switch {
			case errors.Is(err, store.ErrNotFound):
				WriteError(w, http.StatusNotFound, wire.CodeNotFound,
					fmt.Sprintf("task %q has no result file; only a finished analysis task has one", id))
			case err != nil:
				s.Logger().ErrorContext(r.Context(), "api: result file read", "task_id", id, "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"the store could not be read: "+err.Error())
			default:
				writeResult(w, f)
			}
		})
	}})
}

func init() { RegisterBuiltin(registerAttachment) }

func registerAttachment(r *Registry) {
	r.Add(Route{Pattern: "GET /api/v1/tasks/{id}/files/{name}", Handler: func(s *Server) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			id, name := r.PathValue("id"), r.PathValue("name")
			if msg := checkTaskID(id); msg != "" {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, msg)
				return
			}
			ct, err := model.ParseAttachmentName(name)
			if err != nil {
				WriteError(w, http.StatusBadRequest, wire.CodeBadRequest, err.Error())
				return
			}
			a, err := s.Source().TaskAttachment(r.Context(), model.TaskID(id), name)
			switch {
			case errors.Is(err, store.ErrNotFound):
				WriteError(w, http.StatusNotFound, wire.CodeNotFound,
					fmt.Sprintf("task %q has no file %q; a PR report carries its files as attachments", id, name))
			case err != nil:
				s.Logger().ErrorContext(r.Context(), "api: attachment read", "task_id", id, "err", err)
				WriteError(w, http.StatusInternalServerError, wire.CodeInternal,
					"the store could not be read: "+err.Error())
			default:
				writeAttachment(w, ct, a.Body)
			}
		})
	}})
}

// writeAttachment serves body with the result file's safe headers; an image gets the same sandbox.
func writeAttachment(w http.ResponseWriter, contentType string, body []byte) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Security-Policy", resultCSP)
	h.Set("X-Content-Type-Options", noSniff)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(body)
}

// writeResult serves f as html with headers that keep its content away from the UI origin.
func writeResult(w http.ResponseWriter, f model.TaskFile) {
	body := f.Body
	if format, err := model.ParseFileFormat(f.Name); err == nil && format == model.FileMarkdown {
		body = markdownPage(f.Name, f.Body)
	}
	h := w.Header()
	h.Set("Content-Type", resultContentType)
	h.Set("Content-Security-Policy", resultCSP)
	h.Set("X-Content-Type-Options", noSniff)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(body))
}
