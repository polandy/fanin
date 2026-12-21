package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/polandy/fanin/internal/api/wire"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/owner"
)

// errNoteUnsupported is a note sent to an owner channel that cannot hand one on.
var errNoteUnsupported = fmt.Errorf("%w: this owner channel takes no note; leave note out", model.ErrInvalidQuestion)

// resumeTask runs Owner.ResumeTask, or NoteOwner.ResumeTaskNote when the ReasonRequest carries a note (SCENARIOS OA-11, OA-100).
func resumeTask(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.ReasonRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return wire.Ack{}, &bodyError{shape: shapeReason, err: err}
	}
	id := model.TaskID(r.PathValue("id"))
	if req.Note == nil {
		return wire.Ack{Detail: detailTaskResumed}, s.cfg.Owner.ResumeTask(r.Context(), id, req.Reason)
	}
	no, ok := s.cfg.Owner.(NoteOwner)
	if !ok {
		return wire.Ack{}, errNoteUnsupported
	}
	return wire.Ack{Detail: detailTaskResumed}, no.ResumeTaskNote(r.Context(), id, req.Reason, req.Note)
}

// answer runs Owner.AnswerText, or NoteOwner.AnswerNote when the body carries a note (SCENARIOS OA-1, OA-101).
func answer(s *Server, r *http.Request) (wire.Ack, error) {
	var req wire.AnswerRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		return wire.Ack{}, &bodyError{shape: shapeAnswer, err: err}
	}
	ref := owner.Ref{QuestionID: req.QuestionID, Revision: req.Revision}
	id := model.TaskID(r.PathValue("id"))
	var d owner.Delivery
	var err error
	if req.Note == nil {
		d, err = s.cfg.Owner.AnswerText(r.Context(), id, req.Answer, req.Text, ref)
	} else if na, ok := s.cfg.Owner.(NoteOwner); ok {
		d, err = na.AnswerNote(r.Context(), id, req.Answer, req.Text, req.Note, ref)
	} else {
		err = errNoteUnsupported
	}
	if err != nil {
		return wire.Ack{}, err
	}
	if d.Note != "" {
		return wire.Ack{Detail: d.Note}, nil
	}
	if d.Option > 0 {
		return wire.Ack{Detail: fmt.Sprintf("option %d: %s", d.Option, d.Recorded())}, nil
	}
	return wire.Ack{Detail: d.Text}, nil
}
