package faninmcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

var (
	pngData = []byte("\x89PNG\r\n\x1a\nrest")
	jpgData = []byte{0xff, 0xd8, 0xff, 0xe0, 1, 2}
)

const (
	argFiles   = "files"
	imgA       = "a.png"
	outsideMsg = "outside the worktree"
)

const imagesAnswer = `{"branch":"assets/pr-7-widget","commit":"c0ffee","images":[` +
	`{"name":"a.png","url":"https://raw.githubusercontent.com/acme/widget/c0ffee/a.png"},` +
	`{"name":"b.jpg","url":"https://raw.githubusercontent.com/acme/widget/c0ffee/b.jpg"}]}`

func writeFile(t *testing.T, path string, data []byte) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestPRImagesTool covers SCENARIOS AF-6 and AF-7 on the worker side: images inside the worktree are sent, every
// other file is refused before any request.
func TestPRImagesTool(t *testing.T) {
	t.Run("AF-6_sends_the_images_and_names_the_urls", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, "shots", imgA), pngData)
		abs := writeFile(t, filepath.Join(root, "b.jpg"), jpgData)
		fake := &fakeDaemon{status: http.StatusOK, body: imagesAnswer}
		srv := httptest.NewServer(fake)
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL).WithRoot(root)), ToolPRImages,
			map[string]any{"pr": 7, argFiles: []string{"shots/a.png", abs}})
		if isErr {
			t.Fatalf("%s = %q, want success", ToolPRImages, text)
		}
		for _, want := range []string{"assets/pr-7-widget", "![a.png](https://raw.githubusercontent.com/acme/widget/c0ffee/a.png)",
			"![b.jpg](https://raw.githubusercontent.com/acme/widget/c0ffee/b.jpg)"} {
			if !strings.Contains(text, want) {
				t.Errorf("text = %q, want %q", text, want)
			}
		}
		body, err := json.Marshal(PRImagesUpload{PR: 7, Images: []PRImage{{Name: imgA, Content: pngData},
			{Name: "b.jpg", Content: jpgData}}})
		if err != nil {
			t.Fatal(err)
		}
		want := []request{{Path: "/api/v1/runs/r2/pr-images", Auth: "Bearer " + testToken, Body: string(body)}}
		if diff := cmp.Diff(want, fake.got); diff != "" {
			t.Errorf("requests (-want +got):\n%s", diff)
		}
	})
	t.Run("AF-7_refused_files_send_nothing", func(t *testing.T) {
		root, other := t.TempDir(), t.TempDir()
		writeFile(t, filepath.Join(root, "ok.png"), pngData)
		writeFile(t, filepath.Join(root, "notes.txt"), []byte("hello"))
		writeFile(t, filepath.Join(root, "fake.png"), []byte("GIF89a"))
		writeFile(t, filepath.Join(root, "big.png"), append(bytes.Clone(pngData), make([]byte, MaxPRImageBytes)...))
		writeFile(t, filepath.Join(root, "sub", "ok.png"), pngData)
		outside := writeFile(t, filepath.Join(other, "secret.png"), pngData)
		if err := os.Symlink(outside, filepath.Join(root, "link.png")); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(filepath.Join(root, "dir.png"), 0o750); err != nil {
			t.Fatal(err)
		}
		eleven := make([]string, MaxPRImages+1)
		for i := range eleven {
			eleven[i] = "ok.png"
		}
		cases := []struct {
			name  string
			files []string
			want  string
		}{
			{"absolute_path_outside", []string{outside}, outsideMsg},
			{"dotdot_escape", []string{"../" + filepath.Base(other) + "/secret.png"}, outsideMsg},
			{"symlink_out", []string{"link.png"}, outsideMsg},
			{"not_an_image", []string{"notes.txt"}, "no .png, .jpg or .jpeg"},
			{"wrong_content", []string{"fake.png"}, "does not hold the image"},
			{"over_the_size_limit", []string{"big.png"}, "over 2097152"},
			{"too_many", eleven, "name 1 to 10"},
			{"none", nil, "name 1 to 10"},
			{"same_name_twice", []string{"ok.png", "sub/ok.png"}, "twice"},
			{"directory", []string{"dir.png"}, "no regular file"},
			{"missing", []string{"gone.png"}, "name an existing file"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				fake := &fakeDaemon{status: http.StatusOK, body: imagesAnswer}
				srv := httptest.NewServer(fake)
				t.Cleanup(srv.Close)
				text, isErr := call(t, connect(t, newClient(t, srv.URL).WithRoot(root)), ToolPRImages,
					map[string]any{"pr": 7, argFiles: tc.files})
				if !isErr || !strings.Contains(text, tc.want) || strings.Contains(text, "cannot reach") {
					t.Errorf("text = %q (error %v), want a refusal naming %q", text, isErr, tc.want)
				}
				if len(fake.got) != 0 {
					t.Errorf("requests = %v, want none for a refused file", fake.got)
				}
			})
		}
	})
	t.Run("AF-7_without_a_worktree_every_file_is_refused", func(t *testing.T) {
		_, err := newClient(t, "http://127.0.0.1:1").PRImages(t.Context(), PRImages{PR: 7, Files: []string{imgA}})
		if !errors.Is(err, ErrPRImage) {
			t.Errorf("err = %v, want ErrPRImage", err)
		}
	})
	t.Run("AF-7_unreadable_worktree_is_refused", func(t *testing.T) {
		c := newClient(t, "http://127.0.0.1:1").WithRoot(filepath.Join(t.TempDir(), "gone"))
		if _, err := c.PRImages(t.Context(), PRImages{PR: 7, Files: []string{imgA}}); !errors.Is(err, ErrPRImage) {
			t.Errorf("err = %v, want ErrPRImage", err)
		}
	})
	t.Run("AF-8_push_failure_reaches_the_worker", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, imgA), pngData)
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusServiceUnavailable,
			body: `{"error":{"code":"busy","message":"pr-images: push assets/pr-7-widget: forge: HTTP 422 Reference update failed"}}`})
		t.Cleanup(srv.Close)
		text, isErr := call(t, connect(t, newClient(t, srv.URL).WithRoot(root)), ToolPRImages,
			map[string]any{"pr": 7, argFiles: []string{imgA}})
		if !isErr || !strings.Contains(text, "Reference update failed") {
			t.Errorf("text = %q (error %v), want the push failure", text, isErr)
		}
	})
	t.Run("AF-6_answer_without_every_url_is_an_error", func(t *testing.T) {
		root := t.TempDir()
		writeFile(t, filepath.Join(root, imgA), pngData)
		srv := httptest.NewServer(&fakeDaemon{status: http.StatusOK, body: `{"branch":"b","commit":"c","images":[]}`})
		t.Cleanup(srv.Close)
		_, err := newClient(t, srv.URL).WithRoot(root).PRImages(t.Context(), PRImages{PR: 7, Files: []string{imgA}})
		if !errors.Is(err, ErrAnswer) {
			t.Errorf("err = %v, want ErrAnswer", err)
		}
	})
}

// TestCheckPRImages covers SCENARIOS AF-7: fanind's own check of an upload, whatever the client sent.
func TestCheckPRImages(t *testing.T) {
	ok := PRImage{Name: imgA, Content: pngData}
	cases := []struct {
		name   string
		images []PRImage
		ok     bool
	}{
		{"AF-7_png_and_jpeg_pass", []PRImage{ok, {Name: "b.JPEG", Content: jpgData}}, true},
		{"AF-7_none", nil, false},
		{"AF-7_path_in_name", []PRImage{{Name: "../a.png", Content: pngData}}, false},
		{"AF-7_empty", []PRImage{{Name: imgA}}, false},
		{"AF-7_gif", []PRImage{{Name: "a.gif", Content: []byte("GIF89a")}}, false},
		{"AF-7_jpeg_named_png", []PRImage{{Name: imgA, Content: jpgData}}, false},
		{"AF-7_too_big", []PRImage{{Name: imgA, Content: append(bytes.Clone(pngData), make([]byte, MaxPRImageBytes)...)}}, false},
		{"AF-7_twice", []PRImage{ok, ok}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := CheckPRImages(tc.images)
			if tc.ok != (err == nil) || err != nil && !errors.Is(err, ErrPRImage) {
				t.Errorf("CheckPRImages = %v, want ok %v", err, tc.ok)
			}
		})
	}
}
