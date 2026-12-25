package owner

import (
	"context"

	"github.com/polandy/fanin/internal/model"
)

// Notifier pushes notes to the owner about the stored question id; notify.Questions adapts a notify.Notifier.
type Notifier interface {
	NotifyQuestion(ctx context.Context, project, id string, q model.OwnerQuestion) error
	// NotifyLimit tells the owner that a limit on self-help left the open question id to them.
	NotifyLimit(ctx context.Context, project, id string, q model.OwnerQuestion) error
}

// SetNotifier sets the push channel that gets a note per new question; call it before serving.
func (s *Service) SetNotifier(n Notifier) { s.notifier = n }
