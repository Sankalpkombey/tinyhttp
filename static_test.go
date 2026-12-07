package main

import (
	"io"
	"os"
	"path/filepath"
	"testing"
)

// Test file contents, defined once: the same constant is used to write the
// file and to check what Serve returns, so the two can never drift apart.
const (
	secretContent = "TOP SECRET"
	indexContent  = "<h1>Home</h1>"
	styleContent  = "body { color: red; }"
	notesContent  = "dot dot filename"
	pageContent   = "nested page"
	imageContent  = "image data"
	binContent    = "binary data"
)

// newTestSite builds this layout in a fresh temp dir:
//
//	tmp/secret.txt          outside the root: what every attack targets
//	tmp/public/...          the served root
//	public/escape   -> ..            directory symlink pointing outside
//	public/link-out -> ../secret.txt file symlink pointing outside
//	public/link-in  -> index.html    symlink staying inside (must work)
//
// It returns the server and the path of the outside secret.
func newTestSite(t *testing.T) (s *StaticServer, outside string) {
	t.Helper()
	tmp := t.TempDir() // removed automatically when the test ends

	outside = filepath.Join(tmp, "secret.txt")
	if err := os.WriteFile(outside, []byte(secretContent), 0o644); err != nil {
		t.Fatalf("write secret: %v", err)
	}

	public := filepath.Join(tmp, "public")
	if err := os.MkdirAll(filepath.Join(public, "sub"), 0o755); err != nil {
		t.Fatalf("create public dirs: %v", err)
	}

	files := map[string]string{
		"index.html":   indexContent,
		"style.css":    styleContent,
		"..notes.txt":  notesContent,
		"sub/page.txt": pageContent,
		"IMAGE.PNG":    imageContent,
		"data.bin":     binContent,
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(public, name), []byte(body), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}

	// os.Symlink(target, link): relative targets resolve from the link's directory.
	links := []struct{ target, name string }{
		{"..", "escape"},
		{"../secret.txt", "link-out"},
		{"index.html", "link-in"},
	}
	for i, l := range links {
		if err := os.Symlink(l.target, filepath.Join(public, l.name)); err != nil {
			if i == 0 {
				t.Skipf("symlinks not supported: %v", err)
			}
			t.Fatalf("create symlink %s: %v", l.name, err)
		}
	}

	s, err := NewStaticServer(public)
	if err != nil {
		t.Fatalf("NewStaticServer: %v", err)
	}
	return s, outside
}

// serveStatic calls Serve and makes sure any opened file is closed when the
// test ends. (Named serveStatic: serve already exists in server.go.)
func serveStatic(t *testing.T, s *StaticServer, method, path string) *Response {
	t.Helper()
	resp := s.Serve(&Request{Method: method, Path: path})
	if c, ok := resp.BodyReader.(io.Closer); ok {
		t.Cleanup(func() { c.Close() })
	}
	return resp
}

func readBody(t *testing.T, resp *Response) string {
	t.Helper()
	if resp.BodyReader == nil {
		t.Fatal("BodyReader is nil, want a streamed body")
	}
	body, err := io.ReadAll(resp.BodyReader)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	return string(body)
}

func TestStaticServer_ServesFiles(t *testing.T) {
	s, _ := newTestSite(t)

	tests := []struct {
		name        string
		method      string
		path        string
		wantContent string
		wantType    string
	}{
		{"index for /", "GET", "/", indexContent, "text/html; charset=utf-8"},
		{"css", "GET", "/style.css", styleContent, "text/css; charset=utf-8"},
		{"nested file", "GET", "/sub/page.txt", pageContent, "text/plain; charset=utf-8"},
		{"name starting with ..", "GET", "/..notes.txt", notesContent, "text/plain; charset=utf-8"},
		{"uppercase extension", "GET", "/IMAGE.PNG", imageContent, "image/png"},
		{"unknown extension", "GET", "/data.bin", binContent, "application/octet-stream"},
		{"symlink inside root", "GET", "/link-in", indexContent, "text/html; charset=utf-8"},
		// Serve still returns the file for HEAD; the response writer drops the body.
		{"HEAD", "HEAD", "/style.css", styleContent, "text/css; charset=utf-8"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := serveStatic(t, s, tt.method, tt.path)

			if resp.Status != 200 {
				t.Fatalf("status = %d, want 200", resp.Status)
			}
			// Response headers keep the exact key the code wrote (not lowercased).
			if got := resp.Headers["Content-Type"]; got != tt.wantType {
				t.Errorf("Content-Type = %q, want %q", got, tt.wantType)
			}
			if want := int64(len(tt.wantContent)); resp.BodyLen != want {
				t.Errorf("BodyLen = %d, want %d", resp.BodyLen, want)
			}
			if resp.Body != nil {
				t.Errorf("Body = %q, want nil (file must be streamed)", resp.Body)
			}
			if got := readBody(t, resp); got != tt.wantContent {
				t.Errorf("body = %q, want %q", got, tt.wantContent)
			}
		})
	}
}

func TestStaticServer_RejectsPaths(t *testing.T) {
	s, outside := newTestSite(t)

	// The attack target really exists: a 404 below means "blocked",
	// not "nothing there to find".
	if _, err := os.Stat(outside); err != nil {
		t.Fatalf("secret file missing, traversal rows would prove nothing: %v", err)
	}

	tests := []struct {
		name       string
		path       string // raw, exactly as the parser hands it over
		wantStatus int
	}{
		{"dot-dot traversal", "/../secret.txt", 404},
		{"encoded dot-dot", "/%2e%2e/secret.txt", 404},
		{"encoded slash", "/..%2fsecret.txt", 404},
		{"nested traversal", "/sub/../../secret.txt", 404},
		{"directory symlink escape", "/escape/secret.txt", 404},
		{"file symlink escape", "/link-out", 404},
		{"missing file", "/missing.txt", 404},
		{"directory", "/sub", 404},
		{"directory with slash", "/sub/", 404},
		{"invalid percent-encoding", "/%zz", 400},
		{"encoded NUL", "/a%00b", 400},
		{"encoded backslash", "/a%5cb", 400},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resp := serveStatic(t, s, "GET", tt.path)
			if resp.Status != tt.wantStatus {
				t.Errorf("status = %d, want %d", resp.Status, tt.wantStatus)
			}
			if resp.BodyReader != nil {
				t.Errorf("BodyReader set, want nil (a file was opened): %q", readBody(t, resp))
			}
		})
	}
}

func TestStaticServer_RejectsMethod(t *testing.T) {
	s, _ := newTestSite(t)

	resp := serveStatic(t, s, "POST", "/style.css")
	if resp.Status != 405 {
		t.Errorf("status = %d, want 405", resp.Status)
	}
	if got := resp.Headers["Allow"]; got != "GET, HEAD" {
		t.Errorf("Allow = %q, want %q", got, "GET, HEAD")
	}
	if resp.BodyReader != nil {
		t.Error("BodyReader set, want nil")
	}
}

func TestNewStaticServer_DirectoryDoesNotExist(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")

	s, err := NewStaticServer(missing)
	if err == nil {
		t.Fatal("NewStaticServer(missing dir) error = nil, want error")
	}
	if s != nil {
		t.Errorf("server = %v, want nil", s)
	}
}
