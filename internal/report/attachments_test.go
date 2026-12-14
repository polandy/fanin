package report

import (
	"testing"

	"github.com/google/go-cmp/cmp"

	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/pkg/faninmcp"
)

func TestAttachmentsFromWire(t *testing.T) {
	tests := []struct {
		name string
		in   []faninmcp.Attachment
		want []model.Attachment
	}{
		{"none", nil, nil},
		{"two files", []faninmcp.Attachment{{File: "a.html", Content: []byte("<p>a</p>")}, {File: "b.png", Content: []byte("x")}},
			[]model.Attachment{{Name: "a.html", Data: []byte("<p>a</p>")}, {Name: "b.png", Data: []byte("x")}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if diff := cmp.Diff(tt.want, attachmentsFromWire(tt.in)); diff != "" {
				t.Errorf("attachmentsFromWire mismatch (-want +got):\n%s", diff)
			}
		})
	}
}
