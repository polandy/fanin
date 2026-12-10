package model

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
)

// MaxAttachments is the most files one PR report carries.
const MaxAttachments = 10

// ErrBadAttachment is an attachment whose name, type or size fanind refuses.
var ErrBadAttachment = errors.New("model: bad attachment")

// attachmentName is a plain base name: no path, no space, no markup.
var attachmentName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// attachmentTypes maps a file extension to the content type fanind serves it as.
var attachmentTypes = map[string]string{
	".html": "text/html; charset=utf-8", ".htm": "text/html; charset=utf-8",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp",
}

// Attachment is a file a PR report carries: a self-contained html page or an image.
type Attachment struct {
	Name string
	Data []byte
}

// TaskAttachment is a stored attachment of a task; Body is empty in a listing.
type TaskAttachment struct {
	TaskID   TaskID
	RunID    RunID
	Name     string
	Body     []byte
	StoredAt time.Time
}

// ParseAttachmentName returns the content type of an attachment by its name; a name that is no plain base name or
// has another extension is ErrBadAttachment.
func ParseAttachmentName(name string) (string, error) {
	if !attachmentName.MatchString(name) {
		return "", fmt.Errorf("%w: name %q; use a plain file name of letters, digits, dot, dash and underscore",
			ErrBadAttachment, name)
	}
	ct, ok := attachmentTypes[strings.ToLower(path.Ext(name))]
	if !ok {
		return "", fmt.Errorf("%w: %q; name a .html, .png, .jpg, .gif or .webp file", ErrBadAttachment, name)
	}
	return ct, nil
}

// IsHTML reports whether the attachment name is an html page.
func IsHTML(name string) bool {
	ct, err := ParseAttachmentName(name)
	return err == nil && strings.HasPrefix(ct, "text/html")
}

// AttachmentPath is the read-only route that serves attachment name of task id.
func AttachmentPath(id TaskID, name string) string {
	return "/api/v1/tasks/" + string(id) + "/files/" + name
}

func validAttachments(kind ResultKind, as []Attachment) error {
	if len(as) == 0 {
		return nil
	}
	if kind != ResultDonePR && kind != ResultPushed && kind != ResultCommitted {
		return fmt.Errorf("%w: kind %q takes no attachments; send them with %s, %s or %s", ErrInvalidResult, kind,
			ResultDonePR, ResultPushed, ResultCommitted)
	}
	if len(as) > MaxAttachments {
		return fmt.Errorf("%w: %d attachments; send at most %d", ErrInvalidResult, len(as), MaxAttachments)
	}
	seen := map[string]bool{}
	for _, a := range as {
		if _, err := ParseAttachmentName(a.Name); err != nil {
			return fmt.Errorf("%w: %w", ErrInvalidResult, err)
		}
		if len(a.Data) > MaxResultFileBytes {
			return fmt.Errorf("%w: attachment %q is %d bytes, over %d; shrink it", ErrInvalidResult, a.Name,
				len(a.Data), MaxResultFileBytes)
		}
		if seen[a.Name] {
			return fmt.Errorf("%w: attachment %q twice; name each file once", ErrInvalidResult, a.Name)
		}
		seen[a.Name] = true
	}
	return nil
}
