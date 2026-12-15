package review

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/polandy/fanin/internal/atomicfile"
	"github.com/polandy/fanin/internal/forge"
	"github.com/polandy/fanin/internal/model"
	"github.com/polandy/fanin/internal/runtime"
)

// The bounds of the screenshot fetch (SCENARIOS OC-51).
const (
	// ScreenshotDir is the folder below the review worktree that the PR body's screenshots are fetched into.
	ScreenshotDir = ".fanin-screenshots"
	// ScreenshotManifest lists URL, HTTP status, content type and SHA-256 of every screenshot, in ScreenshotDir.
	ScreenshotManifest = "manifest.json"
	// MaxScreenshots is the most screenshots one review fetches.
	MaxScreenshots = 10
	// MaxScreenshotBytes is the most bytes of one screenshot.
	MaxScreenshotBytes = 10 << 20
	// ScreenshotTimeout bounds one fetch, redirects and body included.
	ScreenshotTimeout = 20 * time.Second
	// MaxScreenshotRedirects is the most https redirects one fetch follows.
	MaxScreenshotRedirects = 3
	screenshotPrefix       = "pr-screenshot-"
	schemeHTTPS            = "https"
)

// DefaultScreenshotHosts is the allow-list when review_screenshot_hosts is unset: host, or host/path-prefix.
var DefaultScreenshotHosts = []string{"raw.githubusercontent.com", "github.com/user-attachments/"}

// imageExt maps the content types a screenshot may have to its file extension.
var imageExt = map[string]string{"image/png": "png", "image/jpeg": "jpg", "image/gif": "gif", "image/webp": "webp"}

var (
	shotHeadingRe = regexp.MustCompile(`(?i)^(#{1,6})\s+screenshots?\b`)
	anyHeadingRe  = regexp.MustCompile(`^(#{1,6})\s`)
	mdImageRe     = regexp.MustCompile(`!\[[^\]]*\]\(\s*<?([^\s)>]+)>?`)
	imgTagRe      = regexp.MustCompile(`(?i)<img\b[^>]*?\bsrc\s*=\s*["']([^"']+)["']`)
	bareURLRe     = regexp.MustCompile(`https?://[^\s)<>"'\]]+`)
	imagePathRe   = regexp.MustCompile(`(?i)\.(png|jpe?g|gif|webp)$`)
	hostEntryRe   = regexp.MustCompile(`^[A-Za-z0-9.-]+(:[0-9]+)?(/\S*)?$`)
)

// HTTPDoer sends one HTTP request; *http.Client is the real one.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Option configures New.
type Option func(*Reviewer)

// WithHTTP sets the client the PR body's screenshots are fetched with; the default is NewScreenshotClient.
func WithHTTP(d HTTPDoer) Option { return func(r *Reviewer) { r.http = d } }

// NewScreenshotClient is the bounded client of the screenshot fetch: ScreenshotTimeout, https redirects only.
func NewScreenshotClient() *http.Client {
	return &http.Client{Timeout: ScreenshotTimeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if req.URL.Scheme != schemeHTTPS || len(via) > MaxScreenshotRedirects {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

// Screenshot is one image URL of the PR body's screenshots section and what its fetch gave.
type Screenshot struct {
	URL         string `json:"url"`
	HTTPStatus  int    `json:"http_status,omitempty"`
	ContentType string `json:"content_type,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Bytes       int64  `json:"bytes,omitempty"`
	// Path is the fetched file relative to the review worktree, with slashes; empty when Problem is set.
	Path string `json:"path,omitempty"`
	// CIVerified marks a URL fanind did not fetch because the project's screenshot CI check is green on the head.
	CIVerified bool `json:"ci_verified,omitempty"`
	// Problem is why the URL gave no image; the review reports it as "screenshot <url>: <problem>".
	Problem string `json:"problem,omitempty"`
}

// Finding is the line the review must report for a screenshot with a Problem.
func (s Screenshot) Finding() string { return "screenshot " + s.URL + ": " + s.Problem }

func validateScreenshotHosts(project string, hosts []string) error {
	for i, h := range hosts {
		if !hostEntryRe.MatchString(h) {
			return fmt.Errorf("%w: project %q review_screenshot_hosts[%d] is %q; use host or host/path-prefix, "+
				"without a scheme", runtime.ErrInvalidSpec, project, i, h)
		}
	}
	return nil
}

// screenshotURLs are the image URLs of the body's screenshots sections, in order, each once.
func screenshotURLs(body string, hosts []string) []string {
	var urls []string
	add := func(u string) {
		if !slices.Contains(urls, u) {
			urls = append(urls, u)
		}
	}
	level := 0
	for _, line := range strings.Split(strings.ReplaceAll(body, "\r\n", "\n"), "\n") {
		if m := anyHeadingRe.FindStringSubmatch(line); m != nil && (level == 0 || len(m[1]) <= level) {
			level = 0
			if s := shotHeadingRe.FindStringSubmatch(line); s != nil {
				level = len(s[1])
			}
			continue
		}
		if level == 0 {
			continue
		}
		for _, m := range mdImageRe.FindAllStringSubmatch(line, -1) {
			add(m[1])
		}
		for _, m := range imgTagRe.FindAllStringSubmatch(line, -1) {
			add(m[1])
		}
		for _, u := range bareURLRe.FindAllString(line, -1) {
			if p, err := url.Parse(u); err == nil && (imagePathRe.MatchString(p.Path) || allowedHost(p, hosts)) {
				add(u)
			}
		}
	}
	return urls
}

// allowedHost reports whether u's host, and path prefix where the entry has one, is on the allow-list.
func allowedHost(u *url.URL, hosts []string) bool {
	for _, h := range hosts {
		host, prefix, _ := strings.Cut(h, "/")
		if strings.EqualFold(u.Host, host) && strings.HasPrefix(u.EscapedPath(), "/"+prefix) {
			return true
		}
	}
	return false
}

func (r *Reviewer) screenshotHosts() []string {
	if len(r.cfg.ScreenshotHosts) == 0 {
		return DefaultScreenshotHosts
	}
	return r.cfg.ScreenshotHosts
}

// collectScreenshots fetches the image URLs of the PR body's screenshots section into the worktree and writes the
// manifest; a URL that gives no image is a Screenshot with a Problem, a network failure or a 5xx is an error.
func (r *Reviewer) collectScreenshots(ctx context.Context, pr forge.PR, wt string) ([]Screenshot, error) {
	hosts := r.screenshotHosts()
	urls := screenshotURLs(pr.Body, hosts)
	if len(urls) == 0 {
		return nil, nil
	}
	root := filepath.Join(wt, ScreenshotDir)
	if err := absent(root); err != nil {
		return nil, fmt.Errorf("%w; the PR must not track %s", err, ScreenshotDir)
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return nil, fmt.Errorf("review: create %s: %w", root, err)
	}
	shots := make([]Screenshot, 0, len(urls))
	proven := r.screenshotCheckGreen(pr)
	fetched := 0
	for i, raw := range urls {
		s := Screenshot{URL: raw}
		u, err := url.Parse(raw)
		switch {
		case proven && (err != nil || u.Scheme != schemeHTTPS || !allowedHost(u, hosts) || fetched == MaxScreenshots):
			s.CIVerified = true
		case err != nil || u.Scheme != schemeHTTPS:
			s.Problem = "not https"
		case !allowedHost(u, hosts):
			s.Problem = "host " + u.Host + " not in review_screenshot_hosts"
		case fetched == MaxScreenshots:
			s.Problem = fmt.Sprintf("over the limit of %d screenshots", MaxScreenshots)
		default:
			fetched++
			if s, err = r.fetchScreenshot(ctx, raw, root, i+1); err != nil {
				return nil, err
			}
		}
		shots = append(shots, s)
	}
	manifest, err := json.MarshalIndent(shots, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("review: encode the screenshot manifest: %w", err)
	}
	if err := atomicfile.Write(filepath.Join(root, ScreenshotManifest), manifest, 0o644); err != nil {
		return nil, fmt.Errorf("review: write the screenshot manifest: %w", err)
	}
	return shots, nil
}

func (r *Reviewer) fetchScreenshot(ctx context.Context, raw, root string, n int) (Screenshot, error) {
	s := Screenshot{URL: raw}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return Screenshot{}, fmt.Errorf("%w: screenshot %s: %w", ErrEvidence, raw, err)
	}
	resp, err := r.http.Do(req)
	if err != nil {
		return Screenshot{}, fmt.Errorf("%w: fetch screenshot %s: %w; the next gate tick tries again",
			forge.ErrNetwork, raw, err)
	}
	defer func() { _ = resp.Body.Close() }()
	s.HTTPStatus, s.ContentType = resp.StatusCode, resp.Header.Get("Content-Type")
	if resp.StatusCode >= http.StatusInternalServerError || resp.StatusCode == http.StatusTooManyRequests {
		return Screenshot{}, fmt.Errorf("%w: fetch screenshot %s: HTTP %d; the next gate tick tries again",
			forge.ErrNetwork, raw, resp.StatusCode)
	}
	if resp.StatusCode != http.StatusOK {
		s.Problem = "HTTP " + strconv.Itoa(resp.StatusCode)
		return s, nil
	}
	media, _, _ := mime.ParseMediaType(s.ContentType)
	ext, ok := imageExt[media]
	if !ok {
		s.Problem = fmt.Sprintf("content type %s, not an image", media)
		return s, nil
	}
	tooBig := fmt.Sprintf("more than %d bytes", MaxScreenshotBytes)
	if resp.ContentLength > MaxScreenshotBytes {
		s.Problem = tooBig
		return s, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, MaxScreenshotBytes+1))
	if err != nil {
		return Screenshot{}, fmt.Errorf("%w: read screenshot %s: %w; the next gate tick tries again",
			forge.ErrNetwork, raw, err)
	}
	if len(body) > MaxScreenshotBytes {
		s.Problem = tooBig
		return s, nil
	}
	if sniffed := http.DetectContentType(body); sniffed != media {
		s.Problem = fmt.Sprintf("body is %s, not the %s it claims", sniffed, media)
		return s, nil
	}
	name := screenshotPrefix + strconv.Itoa(n) + "." + ext
	if err := atomicfile.Write(filepath.Join(root, name), body, 0o644); err != nil {
		return Screenshot{}, fmt.Errorf("review: write screenshot %s: %w", name, err)
	}
	h := sha256.Sum256(body)
	s.SHA256, s.Bytes, s.Path = hex.EncodeToString(h[:]), int64(len(body)), ScreenshotDir+"/"+name
	return s, nil
}

// screenshotFiles are the fetched screenshots as files the review must name as inspected.
func screenshotFiles(shots []Screenshot) []File {
	var files []File
	for _, s := range shots {
		if s.Path != "" {
			files = append(files, File{Name: filepath.Base(s.Path), Path: s.Path, Size: s.Bytes, SHA256: s.SHA256})
		}
	}
	return files
}

// screenshotCheckGreen reports whether the project's screenshot check is green on the reviewed head.
func (r *Reviewer) screenshotCheckGreen(pr forge.PR) bool {
	if r.cfg.ScreenshotCheck == "" {
		return false
	}
	for _, c := range forge.LatestPerCheck(pr.Checks) {
		if c.Name == r.cfg.ScreenshotCheck {
			return c.State == forge.CheckSuccess
		}
	}
	return false
}

func writeScreenshotCheck(b *strings.Builder, shots []Screenshot, check, head string) {
	if !slices.ContainsFunc(shots, func(s Screenshot) bool { return s.CIVerified }) {
		return
	}
	fmt.Fprintf(b, "\nCI check %s is success on head %s. It fetches every image linked in the PR body, so the URLs "+
		"it covers count as verified (200, image content type). \"could not fetch\" alone is never a blocker.\n",
		oneLine(check, TextLimit), head)
}

func writeScreenshots(b *strings.Builder, shots []Screenshot) {
	files := screenshotFiles(shots)
	if len(files) > 0 {
		b.WriteString("\nScreenshots of the PR body, fetched by fanind because the review has no network. Open these " +
			"local copies, never the URLs (path relative to the current directory, bytes, SHA-256, source):\n")
		names := make([]string, 0, len(files))
		for _, s := range shots {
			if s.Path != "" {
				fmt.Fprintf(b, "- %s, %d bytes, sha256 %s, from %s\n", s.Path, s.Bytes, s.SHA256, s.URL)
				names = append(names, filepath.Base(s.Path))
			}
		}
		fmt.Fprintf(b, "fanind fetched each of them, so judge each against the change with Read; none of them is "+
			"unverifiable. In the comment, name every one on a line `%s %s`.\n", InspectedLabel,
			strings.Join(names, ", "))
	}
	var bad []string
	for _, s := range shots {
		if s.Problem != "" {
			bad = append(bad, s.Finding())
		}
	}
	if len(bad) == 0 {
		return
	}
	fmt.Fprintf(b, "\nThese screenshot URLs of the PR body did not give an image when fanind fetched them. Report "+
		"each as a blocker of class `%s` whose summary is the line as written:\n- %s\n",
		model.BlockerDescription, strings.Join(bad, "\n- "))
}

// unreported returns an unreadableError naming the screenshot findings body does not carry.
func unreported(body string, shots []Screenshot) error {
	plain := strings.NewReplacer("*", "", "`", "").Replace(body)
	var missing []string
	for _, s := range shots {
		if s.Problem != "" && !strings.Contains(plain, s.Finding()) {
			missing = append(missing, s.Finding())
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return unreadableError{reason: "does not report the screenshot findings " + strings.Join(missing, "; ")}
}
