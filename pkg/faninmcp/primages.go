package faninmcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Limits of one fanin_pr_images call (SCENARIOS AF-6, AF-7).
const (
	MaxPRImages     = 10
	MaxPRImageBytes = 2 << 20
)

// ErrPRImage is an image fanin_pr_images refuses: its path, name, type, size or count.
var ErrPRImage = errors.New("faninmcp: PR image refused")

// prImageName is a plain base name: no path, no space, no markup.
var prImageName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,99}$`)

// prImageMagic maps each allowed extension to the leading bytes of its format.
var prImageMagic = map[string][]byte{
	".png":  []byte("\x89PNG\r\n\x1a\n"),
	".jpg":  {0xff, 0xd8, 0xff},
	".jpeg": {0xff, 0xd8, 0xff},
}

// PRImagesPath is the daemon route that pushes a run's PR images to the PR's assets branch.
func PRImagesPath(run string) string { return "/api/v1/runs/" + url.PathEscape(run) + "/pr-images" }

// PRImages is the input of fanin_pr_images: the PR and the image paths inside the run's worktree.
type PRImages struct {
	PR    int      `json:"pr" jsonschema:"the number of this task's pull request the images are for"`
	Files []string `json:"files" jsonschema:"1 to 10 paths of .png or .jpg files inside your worktree, at most 2 MiB each"`
}

// PRImage is one image of an upload: its base name and bytes.
type PRImage struct {
	Name    string `json:"name"`
	Content []byte `json:"content"`
}

// PRImagesUpload is the body of the pr-images route: the MCP tool fills it from PRImages.
type PRImagesUpload struct {
	PR     int       `json:"pr"`
	Images []PRImage `json:"images"`
}

// PRImageURL is the raw URL of one pushed image.
type PRImageURL struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// PRImagesAnswer is fanind's answer: the assets branch, its new commit and the URL of each image.
type PRImagesAnswer struct {
	Branch string       `json:"branch"`
	Commit string       `json:"commit"`
	Images []PRImageURL `json:"images"`
}

// Text renders the answer for the worker: one Markdown image line per file, ready for the PR body.
func (a PRImagesAnswer) Text() string {
	var b strings.Builder
	fmt.Fprintf(&b, "fanind pushed %d image(s) to branch %s (commit %s); put these lines into the PR body:", len(a.Images),
		a.Branch, a.Commit)
	for _, im := range a.Images {
		fmt.Fprintf(&b, "\n![%s](%s)", im.Name, im.URL)
	}
	return b.String()
}

// CheckPRImages checks an upload: 1 to MaxPRImages images, each a plain unique name, PNG or JPEG by name and
// content, not empty and at most MaxPRImageBytes; anything else is ErrPRImage.
func CheckPRImages(images []PRImage) error {
	if len(images) == 0 || len(images) > MaxPRImages {
		return fmt.Errorf("%w: %d files; send 1 to %d", ErrPRImage, len(images), MaxPRImages)
	}
	seen := map[string]bool{}
	for _, im := range images {
		if err := checkPRImage(im.Name, im.Content); err != nil {
			return err
		}
		if seen[im.Name] {
			return fmt.Errorf("%w: %q twice; give each image its own file name", ErrPRImage, im.Name)
		}
		seen[im.Name] = true
	}
	return nil
}

func checkPRImage(name string, data []byte) error {
	if !prImageName.MatchString(name) {
		return fmt.Errorf("%w: name %q; use a plain file name of letters, digits, dot, dash and underscore",
			ErrPRImage, name)
	}
	magic, ok := prImageMagic[strings.ToLower(filepath.Ext(name))]
	if !ok {
		return fmt.Errorf("%w: %q is no .png, .jpg or .jpeg file; render the image as PNG or JPEG", ErrPRImage, name)
	}
	switch {
	case len(data) == 0:
		return fmt.Errorf("%w: %q is empty", ErrPRImage, name)
	case len(data) > MaxPRImageBytes:
		return fmt.Errorf("%w: %q is %d bytes, over %d; crop or compress it", ErrPRImage, name, len(data),
			MaxPRImageBytes)
	case !bytes.HasPrefix(data, magic):
		return fmt.Errorf("%w: %q does not hold the image its extension names; save it as real PNG or JPEG",
			ErrPRImage, name)
	}
	return nil
}

// PRImages reads each image inside the client's root and sends them to fanind, which pushes them to the PR's
// assets branch (SCENARIOS AF-6, AF-7); a refused file sends nothing.
func (c *Client) PRImages(ctx context.Context, in PRImages) (PRImagesAnswer, error) {
	if len(in.Files) == 0 || len(in.Files) > MaxPRImages {
		return PRImagesAnswer{}, fmt.Errorf("%w: %d files; name 1 to %d", ErrPRImage, len(in.Files), MaxPRImages)
	}
	up := PRImagesUpload{PR: in.PR, Images: make([]PRImage, 0, len(in.Files))}
	for _, f := range in.Files {
		im, err := c.readPRImage(f)
		if err != nil {
			return PRImagesAnswer{}, err
		}
		up.Images = append(up.Images, im)
	}
	if err := CheckPRImages(up.Images); err != nil {
		return PRImagesAnswer{}, err
	}
	var res PRImagesAnswer
	if err := c.post(ctx, PRImagesPath(c.run), up, &res); err != nil {
		return PRImagesAnswer{}, err
	}
	if len(res.Images) != len(up.Images) {
		return PRImagesAnswer{}, fmt.Errorf("%w: POST %s answered %d URLs for %d images; update fanin", ErrAnswer,
			PRImagesPath(c.run), len(res.Images), len(up.Images))
	}
	return res, nil
}

// readPRImage reads one regular file whose real path lies inside the root, refusing it before reading when too big.
func (c *Client) readPRImage(file string) (PRImage, error) {
	if c.root == "" {
		return PRImage{}, fmt.Errorf("%w: the worker MCP server knows no worktree; start it in the run's worktree",
			ErrPRImage)
	}
	root, err := filepath.EvalSymlinks(c.root)
	if err != nil {
		return PRImage{}, fmt.Errorf("%w: worktree %s: %w", ErrPRImage, c.root, err)
	}
	p := file
	if !filepath.IsAbs(p) {
		p = filepath.Join(c.root, p)
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return PRImage{}, fmt.Errorf("%w: %s: %w; name an existing file inside your worktree", ErrPRImage, file, err)
	}
	if !inside(root, real) {
		return PRImage{}, fmt.Errorf("%w: %s lies outside the worktree %s; save the image inside it", ErrPRImage, file,
			c.root)
	}
	info, err := os.Stat(real)
	switch {
	case err != nil:
		return PRImage{}, fmt.Errorf("%w: %s: %w", ErrPRImage, file, err)
	case !info.Mode().IsRegular():
		return PRImage{}, fmt.Errorf("%w: %s is no regular file", ErrPRImage, file)
	case info.Size() > MaxPRImageBytes:
		return PRImage{}, fmt.Errorf("%w: %s is %d bytes, over %d; crop or compress it", ErrPRImage, file,
			info.Size(), MaxPRImageBytes)
	}
	data, err := os.ReadFile(real)
	if err != nil {
		return PRImage{}, fmt.Errorf("%w: %s: %w", ErrPRImage, file, err)
	}
	return PRImage{Name: filepath.Base(file), Content: data}, nil
}

// inside reports whether path p lies in dir; both are real paths.
func inside(dir, p string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
