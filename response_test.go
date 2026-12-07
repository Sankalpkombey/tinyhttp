package main

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"
)

// writeResponse runs responseWriter.write against an in-memory buffer
// and returns exactly the bytes a client would have received.
func writeResponse(t *testing.T, req *Request, resp *Response) (raw string, err error) {
	t.Helper()
	var buf bytes.Buffer // the fake "connection"
	rw := &responseWriter{bw: bufio.NewWriter(&buf)}
	err = rw.write(req, resp) // write flushes on its own
	return buf.String(), err
}

func splitResponse(
	t *testing.T,
	raw string,
) (statusLine string, headers map[string]string, body string) {
	t.Helper()

	head, body, found := strings.Cut(raw, "\r\n\r\n")
	if !found {
		t.Fatalf("response missing header/body separator: %q", raw)
	}

	lines := strings.Split(head, "\r\n")
	if len(lines) < 1 {
		t.Fatalf("response missing status line: %q", raw)
	}

	statusLine = lines[0]
	headers = make(map[string]string)

	for _, line := range lines[1:] {
		key, value, found := strings.Cut(line, ": ")
		if !found {
			t.Fatalf("malformed header line: %q", line)
		}
		headers[key] = value
	}

	return statusLine, headers, body
}

func TestResponseFraming(t *testing.T) {

	const defaultContentType = "text/plain; charset=utf-8"

	tests := []struct {
		name       string
		req        *Request
		resp       *Response
		wantStatus string
		wantLength string
		wantType   string
		wantBody   string
		noLength   bool
		noType     bool
	}{
		{
			name: "plain 200 with body",
			req:  &Request{Method: "GET", Version: "HTTP/1.1"},
			resp: &Response{
				Status: 200,
				Body:   []byte("hello"),
			},
			wantStatus: "HTTP/1.1 200 OK",
			wantLength: "5",
			wantType:   defaultContentType,
			wantBody:   "hello",
		},
		{
			name: "handler Content-Type is preserved",
			req:  &Request{Method: "GET", Version: "HTTP/1.1"},
			resp: &Response{
				Status: 200,
				Body:   []byte("hello"),
				Headers: map[string]string{
					"Content-Type": "application/json",
				},
			},
			wantStatus: "HTTP/1.1 200 OK",
			wantLength: "5",
			wantType:   "application/json",
			wantBody:   "hello",
		},
		{
			name: "zero status defaults to 200",
			req:  &Request{Method: "GET", Version: "HTTP/1.1"},
			resp: &Response{
				Status: 0,
				Body:   []byte("hello"),
			},
			wantStatus: "HTTP/1.1 200 OK",
			wantLength: "5",
			wantType:   defaultContentType,
			wantBody:   "hello",
		},
		{
			name: "unknown status code",
			req:  &Request{Method: "GET", Version: "HTTP/1.1"},
			resp: &Response{
				Status: 299,
				Body:   []byte("hello"),
			},
			wantStatus: "HTTP/1.1 299 Unknown Status",
			wantLength: "5",
			wantType:   defaultContentType,
			wantBody:   "hello",
		},
		{
			name: "HEAD sends headers but no body",
			req:  &Request{Method: "HEAD", Version: "HTTP/1.1"},
			resp: &Response{
				Status: 200,
				Body:   []byte("hello"),
			},
			wantStatus: "HTTP/1.1 200 OK",
			wantLength: "5",
			wantType:   defaultContentType,
			wantBody:   "",
		},
		{
			name: "204 removes body and entity headers",
			req:  &Request{Method: "GET", Version: "HTTP/1.1"},
			resp: &Response{
				Status: 204,
				Body:   []byte("should-not-appear"),
				Headers: map[string]string{
					"Content-Length": "999",
					"Content-Type":   "text/html",
				},
			},
			wantStatus: "HTTP/1.1 204 No Content",
			wantBody:   "",
			noLength:   true,
			noType:     true,
		},
		{
			name: "304 sends no body",
			req:  &Request{Method: "GET", Version: "HTTP/1.1"},
			resp: &Response{
				Status: 304,
				Body:   []byte("should-not-appear"),
			},
			wantStatus: "HTTP/1.1 304 Not Modified",
			wantBody:   "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			raw, err := writeResponse(t, tc.req, tc.resp)
			if err != nil {
				t.Fatalf("writeResponse() error = %v", err)
			}

			statusLine, headers, body := splitResponse(t, raw)

			if statusLine != tc.wantStatus {
				t.Errorf("status line = %q, want %q",
					statusLine, tc.wantStatus)
			}

			if body != tc.wantBody {
				t.Errorf("body = %q, want %q", body, tc.wantBody)
			}

			if tc.noLength {
				if _, ok := headers["Content-Length"]; ok {
					t.Errorf("Content-Length should be absent, got %q",
						headers["Content-Length"])
				}
			} else if got := headers["Content-Length"]; got != tc.wantLength {
				t.Errorf("Content-Length = %q, want %q",
					got, tc.wantLength)
			}

			if tc.noType {
				if _, ok := headers["Content-Type"]; ok {
					t.Errorf("Content-Type should be absent, got %q",
						headers["Content-Type"])
				}
			} else if got := headers["Content-Type"]; got != tc.wantType {
				t.Errorf("Content-Type = %q, want %q",
					got, tc.wantType)
			}
		})
	}
}

func TestResponseRejectInvalidHeaders(t *testing.T) {
	tests := []struct {
		name    string
		headers map[string]string
	}{
		{
			name: "CRLF in header value",
			headers: map[string]string{
				"X-Test": "safe\r\nInjected: yes",
			},
		},
		{
			name: "invalid header name",
			headers: map[string]string{
				"bad header": "value",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			bw := bufio.NewWriter(&buf)
			rw := &responseWriter{bw: bw}

			resp := &Response{
				Status:  200,
				Body:    []byte("hello"),
				Headers: tc.headers,
			}
			req := &Request{Method: "GET", Version: "HTTP/1.1"}

			err := rw.write(req, resp)
			if err == nil {
				t.Fatalf("expected error writing invalid headers, got none")
			}

			if buf.Len() != 0 {
				t.Errorf("expected no output, got %q", buf.String())
			}

			if rw.committed {
				t.Errorf("responseWriter.committed = true, want false")
			}
		})
	}
}

func TestResponseWriterCannotWriteTwice(t *testing.T) {
	var buf bytes.Buffer
	bw := bufio.NewWriter(&buf)
	rw := &responseWriter{bw: bw}

	req := &Request{Method: "GET", Version: "HTTP/1.1"}
	resp := &Response{
		Status: 200,
		Body:   []byte("first"),
	}

	if err := rw.write(req, resp); err != nil {
		t.Fatalf("first write failed: %v", err)
	}

	if !rw.committed {
		t.Errorf("responseWriter.committed = false, want true")
	}

	before := buf.Len()

	err := rw.write(req, resp)
	if err == nil {
		t.Fatalf("second write succeeded, want error")
	}

	if got := buf.Len(); got != before {
		t.Errorf("buffer length after second write = %d, want %d", got, before)
	}
}

type trackingReader struct {
	*bytes.Reader
	closed bool
}

func newTrackingReader(data string) *trackingReader {
	return &trackingReader{Reader: bytes.NewReader([]byte(data))}
}

func (tr *trackingReader) Close() error {
	tr.closed = true
	return nil
}

func TestResponseStreaming(t *testing.T) {
	t.Run("BodyReader streams and closes", func(t *testing.T) {
		reader := newTrackingReader("streamed file contents")

		req := &Request{
			Method:  "GET",
			Version: "HTTP/1.1",
		}
		resp := &Response{
			Status:     200,
			BodyReader: reader,
			BodyLen:    int64(len("streamed file contents")),
		}

		raw, err := writeResponse(t, req, resp)
		if err != nil {
			t.Fatalf("writeResponse() error = %v", err)
		}

		_, _, body := splitResponse(t, raw)

		if body != "streamed file contents" {
			t.Errorf("body = %q, want streamed file contents", body)
		}

		if !reader.closed {
			t.Error("reader was not closed")
		}
	})

	t.Run("HEAD sends no body but closes reader", func(t *testing.T) {
		reader := newTrackingReader("large file contents")

		req := &Request{
			Method:  "HEAD",
			Version: "HTTP/1.1",
		}
		resp := &Response{
			Status:     200,
			BodyReader: reader,
			BodyLen:    int64(len("large file contents")),
		}

		raw, err := writeResponse(t, req, resp)
		if err != nil {
			t.Fatalf("writeResponse() error = %v", err)
		}

		_, headers, body := splitResponse(t, raw)

		if body != "" {
			t.Errorf("HEAD body = %q, want empty", body)
		}

		if got := headers["Content-Length"]; got != "19" {
			t.Errorf("Content-Length = %q, want 19", got)
		}

		if !reader.closed {
			t.Error("reader was not closed for HEAD")
		}
	})

	t.Run("short BodyReader returns error", func(t *testing.T) {
		reader := newTrackingReader("abc")

		req := &Request{
			Method:  "GET",
			Version: "HTTP/1.1",
		}
		resp := &Response{
			Status:     200,
			BodyReader: reader,
			BodyLen:    10, // Claims 10 bytes, but only 3 exist.
		}

		_, err := writeResponse(t, req, resp)
		if err == nil {
			t.Fatal("writeResponse() error = nil, want short-body error")
		}

		if !reader.closed {
			t.Error("reader was not closed after short body")
		}
	})
}

type errWriter struct {
	budget int
}

func (w *errWriter) Write(p []byte) (int, error) {
	if w.budget <= 0 {
		return 0, errors.New("simulated write failure")
	}

	if len(p) > w.budget {
		n := w.budget
		w.budget = 0
		return n, errors.New("simulated write failure")
	}

	w.budget -= len(p)
	return len(p), nil
}

func TestResponseWriteErrors(t *testing.T) {
	tests := []struct {
		name    string
		budget  int
		wantErr bool
	}{
		{
			name:    "failure after about 10 bytes",
			budget:  10,
			wantErr: true,
		},
		{
			name:    "headers fit but body does not",
			budget:  256,
			wantErr: true,
		},
		{
			name:    "large budget succeeds",
			budget:  10000,
			wantErr: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ew := &errWriter{budget: tc.budget}
			bw := bufio.NewWriterSize(ew, 16)

			rw := &responseWriter{bw: bw}

			req := &Request{
				Method:  "GET",
				Version: "HTTP/1.1",
			}
			resp := &Response{
				Status: 200,
				Body:   []byte(strings.Repeat("x", 5000)),
			}

			err := rw.write(req, resp)

			if tc.wantErr && err == nil {
				t.Fatal("write() error = nil, want error")
			}

			if !tc.wantErr && err != nil {
				t.Fatalf("write() error = %v, want nil", err)
			}
		})
	}
}
