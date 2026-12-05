package main

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

var mimeTypes = map[string]string{
	".html": "text/html; charset=utf-8",
	".css":  "text/css; charset=utf-8",
	".js":   "text/javascript; charset=utf-8",
	".json": "application/json",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".svg":  "image/svg+xml",
	".txt":  "text/plain; charset=utf-8",
}

func contentType(path string) string {
	ext := strings.ToLower(filepath.Ext(path))
	if mime, ok := mimeTypes[ext]; ok {
		return mime
	}
	return "application/octet-stream"
}

type StaticServer struct {
	Root string // absolute, symlink-free path to the served directory
}

// NewStaticServer resolves dir once at startup. The containment check in
// Serve compares against Root, so Root must be in the same fully resolved
// form as the per-request paths.
func NewStaticServer(dir string) (*StaticServer, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	return &StaticServer{Root: root}, nil
}

func notFound() *Response {
	return &Response{Status: 404, Body: []byte("Not Found\n")}
}

func badRequest() *Response {
	return &Response{Status: 400, Body: []byte("Bad Request\n")}
}

func (s *StaticServer) Serve(req *Request) *Response {
	if req.Method != "GET" && req.Method != "HEAD" {
		return &Response{
			Status:  405,
			Headers: map[string]string{"Allow": "GET, HEAD"},
			Body:    []byte("Method Not Allowed\n"),
		}
	}

	decoded, err := url.PathUnescape(req.Path)
	if err != nil {
		return badRequest()
	}
	if strings.ContainsAny(decoded, "\x00\\") {
		return badRequest()
	}
	if decoded == "/" {
		decoded = "/index.html"
	}

	full := filepath.Join(s.Root, filepath.Clean("/"+decoded))

	// Resolve symlinks so a link inside public/ pointing outside is caught below.
	resolved, err := filepath.EvalSymlinks(full)
	if err != nil {
		return notFound()
	}
	rel, err := filepath.Rel(s.Root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return notFound()
	}

	file, err := os.Open(resolved)
	if err != nil {
		return notFound()
	}
	// From here on, Serve owns the file: every error return must close it.
	info, err := file.Stat()
	if err != nil || info.IsDir() {
		file.Close()
		return notFound()
	}

	// Success: ownership passes to responseWriter.write, which closes it
	// after streaming (see its io.Closer check). Do NOT close it here.
	return &Response{
		Status:     200,
		Headers:    map[string]string{"Content-Type": contentType(resolved)},
		BodyReader: file,
		BodyLen:    info.Size(),
	}
}
