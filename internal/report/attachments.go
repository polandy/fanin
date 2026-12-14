package report

import (
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

// attachmentsFromWire maps the reported mockup files to model attachments.
func attachmentsFromWire(in []faninmcp.Attachment) []model.Attachment {
	var out []model.Attachment
	for _, a := range in {
		out = append(out, model.Attachment{Name: a.File, Data: a.Content})
	}
	return out
}
