package main

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"reflect"
	"strings"
	"testing"
	"time"
)

func parse(t *testing.T, raw string) (*Request, error) {
	t.Helper()
	reader := bufio.NewReaderSize(strings.NewReader(raw), readBufferSize)
	return parseRequest(reader, io.Discard)
}

func TestParseValidRequests(t *testing.T) {
	tests := []struct {
		name        string
		raw         string
		wantMethod  string
		wantPath    string
		wantVersion string
		wantQuery   string
		wantBody    string
		wantHeaders map[string]string
	}{
		{
			name: "basic GET request",
			raw: "GET /hello HTTP/1.1\r\n" +
				"Host: localhost\r\n\r\n",
			wantMethod:  "GET",
			wantPath:    "/hello",
			wantVersion: "HTTP/1.1",
			wantQuery:   "",
			wantBody:    "",
			wantHeaders: map[string]string{
				"host": "localhost",
			},
		},
		{
			name: "request with query",
			raw: "GET /hello?x=1&y=2 HTTP/1.1\r\n" +
				"Host: localhost\r\n\r\n",
			wantMethod:  "GET",
			wantPath:    "/hello",
			wantVersion: "HTTP/1.1",
			wantQuery:   "x=1&y=2",
			wantBody:    "",
			wantHeaders: map[string]string{
				"host": "localhost",
			},
		},
		{
			name: "multiple question marks",
			raw: "GET /a?b?c HTTP/1.1\r\n" +
				"Host: localhost\r\n\r\n",
			wantMethod:  "GET",
			wantPath:    "/a",
			wantVersion: "HTTP/1.1",
			wantQuery:   "b?c",
			wantBody:    "",
			wantHeaders: map[string]string{
				"host": "localhost",
			},
		},
		{
			name: "POST with body",
			raw: "POST /hello HTTP/1.1\r\n" +
				"Host: localhost\r\n" +
				"Content-Length: 5\r\n\r\n" +
				"hello",
			wantMethod:  "POST",
			wantPath:    "/hello",
			wantVersion: "HTTP/1.1",
			wantQuery:   "",
			wantBody:    "hello",
			wantHeaders: map[string]string{
				"host":           "localhost",
				"content-length": "5",
			},
		},
		{
			name:        "HTTP 1.0 without Host",
			raw:         "GET /hello HTTP/1.0\r\n\r\n",
			wantMethod:  "GET",
			wantPath:    "/hello",
			wantVersion: "HTTP/1.0",
			wantQuery:   "",
			wantBody:    "",
			wantHeaders: map[string]string{},
		},
		{
			name: "lowercase header name",
			raw: "GET /hello HTTP/1.1\r\n" +
				"Host: localhost\r\n" +
				"X-Mixed-Case: v\r\n\r\n",
			wantMethod:  "GET",
			wantPath:    "/hello",
			wantVersion: "HTTP/1.1",
			wantQuery:   "",
			wantBody:    "",
			wantHeaders: map[string]string{
				"host":         "localhost",
				"x-mixed-case": "v",
			},
		},
		{
			name: "trim header value",
			raw: "GET /hello HTTP/1.1\r\n" +
				"Host: localhost\r\n" +
				"X-A:  \t v \t\r\n\r\n",
			wantMethod:  "GET",
			wantPath:    "/hello",
			wantVersion: "HTTP/1.1",
			wantQuery:   "",
			wantBody:    "",
			wantHeaders: map[string]string{
				"host": "localhost",
				"x-a":  "v",
			},
		},
		{
			name: "duplicate Accept headers",
			raw: "GET /hello HTTP/1.1\r\n" +
				"Host: localhost\r\n" +
				"Accept: a\r\n" +
				"Accept: b\r\n\r\n",
			wantMethod:  "GET",
			wantPath:    "/hello",
			wantVersion: "HTTP/1.1",
			wantQuery:   "",
			wantBody:    "",
			wantHeaders: map[string]string{
				"host":   "localhost",
				"accept": "a, b",
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req, err := parse(t, tc.raw)
			if err != nil {
				t.Fatalf("parse() returned error: %v", err)
			}

			if req.Method != tc.wantMethod {
				t.Errorf("Method = %q, want %q", req.Method, tc.wantMethod)
			}

			if req.Path != tc.wantPath {
				t.Errorf("Path = %q, want %q", req.Path, tc.wantPath)
			}

			if req.Version != tc.wantVersion {
				t.Errorf("Version = %q, want %q", req.Version, tc.wantVersion)
			}

			if req.Query != tc.wantQuery {
				t.Errorf("Query = %q, want %q", req.Query, tc.wantQuery)
			}

			if string(req.Body) != tc.wantBody {
				t.Errorf("Body = %q, want %q", string(req.Body), tc.wantBody)
			}

			if !reflect.DeepEqual(req.Headers, tc.wantHeaders) {
				t.Errorf("Headers = %#v, want %#v", req.Headers, tc.wantHeaders)
			}
		})
	}
}

func statusFromError(t *testing.T, err error) int {
	t.Helper()

	var pe *parseError

	if !errors.As(err, &pe) {
		t.Fatalf("expected parseError, got %T", err)
	}
	return pe.Status
}

func requestWithHeaders(headers string) string {
	return "GET / HTTP/1.1\r\n" +
		headers +
		"\r\n"
}

func TestParseBadRequests(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		wantStatus int
	}{
		{
			name:       "missing Host",
			raw:        "GET / HTTP/1.1\r\n\r\n",
			wantStatus: 400,
		},
		{
			name: "bare LF",
			raw: "GET / HTTP/1.1\n" +
				"Host: localhost\n\n",
			wantStatus: 400,
		},
		{
			name:       "space before colon",
			raw:        requestWithHeaders("Host : x\r\n"),
			wantStatus: 400,
		},
		{
			name:       "invalid header name",
			raw:        requestWithHeaders("X@Bad: x\r\n"),
			wantStatus: 400,
		},
		{
			name:       "folded header",
			raw:        requestWithHeaders("Host: localhost\r\n folded\r\n"),
			wantStatus: 400,
		},
		{
			name: "duplicate Host",
			raw: requestWithHeaders(
				"Host: a\r\nHost: b\r\n",
			),
			wantStatus: 400,
		},
		{
			name: "duplicate Content-Length",
			raw: requestWithHeaders(
				"Host: localhost\r\n" +
					"Content-Length: 1\r\n" +
					"Content-Length: 1\r\n",
			),
			wantStatus: 400,
		},
		{
			name: "invalid Content-Length abc",
			raw: requestWithHeaders(
				"Host: localhost\r\nContent-Length: abc\r\n",
			),
			wantStatus: 400,
		},
		{
			name: "invalid Content-Length negative",
			raw: requestWithHeaders(
				"Host: localhost\r\nContent-Length: -5\r\n",
			),
			wantStatus: 400,
		},
		{
			name: "invalid Content-Length plus sign",
			raw: requestWithHeaders(
				"Host: localhost\r\nContent-Length: +5\r\n",
			),
			wantStatus: 400,
		},
		{
			name: "invalid Content-Length comma",
			raw: requestWithHeaders(
				"Host: localhost\r\nContent-Length: 5, 5\r\n",
			),
			wantStatus: 400,
		},
		{
			name: "Content-Length with Transfer-Encoding",
			raw: requestWithHeaders(
				"Host: localhost\r\n" +
					"Content-Length: 5\r\n" +
					"Transfer-Encoding: chunked\r\n",
			),
			wantStatus: 400,
		},
		{
			name: "unsupported chunked transfer",
			raw: requestWithHeaders(
				"Host: localhost\r\nTransfer-Encoding: chunked\r\n",
			),
			wantStatus: 501,
		},
		{
			name: "unsupported CONNECT",
			raw: "CONNECT example.com:443 HTTP/1.1\r\n" +
				"Host: example.com\r\n\r\n",
			wantStatus: 501,
		},
		{
			name:       "lowercase method",
			raw:        "get / HTTP/1.1\r\nHost: localhost\r\n\r\n",
			wantStatus: 400,
		},
		{
			name:       "absolute target",
			raw:        "GET http://x/ HTTP/1.1\r\nHost: x\r\n\r\n",
			wantStatus: 400,
		},
		{
			name:       "unsupported HTTP version",
			raw:        "GET / HTTP/2.0\r\nHost: localhost\r\n\r\n",
			wantStatus: 505,
		},
		{
			name:       "malformed HTTP version",
			raw:        "GET / HTTP/1\r\nHost: localhost\r\n\r\n",
			wantStatus: 400,
		},
		{
			name: "request line too long",
			raw: "GET /" +
				strings.Repeat("a", readBufferSize) +
				" HTTP/1.1\r\nHost: localhost\r\n\r\n",
			wantStatus: 414,
		},
		{
			name:       "101 headers",
			raw:        buildHeaders(101),
			wantStatus: 431,
		},
		{
			name:       "header block over 16 KB",
			raw:        buildLargeHeaderBlock(),
			wantStatus: 431,
		},
		{
			name: "body too large",
			raw: "POST / HTTP/1.1\r\n" +
				"Host: localhost\r\n" +
				"Content-Length: 1048577\r\n\r\n",
			wantStatus: 413,
		},
		{
			name:       "unsupported Expect",
			raw:        requestWithHeaders("Host: localhost\r\nExpect: foo\r\n"),
			wantStatus: 417,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parse(t, tc.raw)
			if err == nil {
				t.Fatal("expected parse error, got nil")
			}

			gotStatus := statusFromError(t, err)
			if gotStatus != tc.wantStatus {
				t.Errorf("status = %d, want %d", gotStatus, tc.wantStatus)
			}
		})
	}
}

func buildHeaders(count int) string {
	var b strings.Builder

	b.WriteString("GET / HTTP/1.1\r\n")
	b.WriteString("Host: localhost\r\n")

	// Host is already one header, so add count-1 more.
	for i := 1; i < count; i++ {
		fmt.Fprintf(&b, "X-H%d: v\r\n", i)
	}

	b.WriteString("\r\n")
	return b.String()
}

func buildLargeHeaderBlock() string {
	var b strings.Builder

	b.WriteString("GET / HTTP/1.1\r\n")
	b.WriteString("Host: localhost\r\n")

	// Each value is about 6000 bytes.
	for i := 0; i < 3; i++ {
		fmt.Fprintf(&b, "X-Large%d: %s\r\n", i,
			strings.Repeat("a", 6000))
	}

	b.WriteString("\r\n")
	return b.String()
}

func TestParseRequestBoundaries(t *testing.T) {
	t.Run("exactly 100 headers", func(t *testing.T) {
		raw := buildHeaders(100)

		req, err := parse(t, raw)
		if err != nil {
			t.Fatalf("parse() returned error: %v", err)
		}

		if len(req.Headers) != 100 {
			t.Errorf("header count = %d, want 100", len(req.Headers))
		}
	})

	t.Run("exactly 1 MB body", func(t *testing.T) {
		body := strings.Repeat("a", 1048576)

		raw := "POST / HTTP/1.1\r\n" +
			"Host: localhost\r\n" +
			"Content-Length: 1048576\r\n\r\n" +
			body

		req, err := parse(t, raw)
		if err != nil {
			t.Fatalf("parse() returned error: %v", err)
		}

		if len(req.Body) != 1048576 {
			t.Errorf("body length = %d, want 1048576", len(req.Body))
		}
	})
}

func TestParseRequestBackToBack(t *testing.T) {
	// Request #1 has a body; its blank line comes AFTER Content-Length.
	// Exactly 5 body bytes must be consumed so request #2 starts cleanly.
	raw := "POST /a HTTP/1.1\r\n" +
		"Host: localhost\r\n" +
		"Content-Length: 5\r\n\r\n" +
		"hello" +
		"GET /b HTTP/1.1\r\n" +
		"Host: localhost\r\n\r\n"

	reader := bufio.NewReaderSize(strings.NewReader(raw), readBufferSize)

	req1, err := parseRequest(reader, io.Discard)
	if err != nil {
		t.Fatalf("request 1: parseRequest() returned error: %v", err)
	}
	if req1.Method != "POST" {
		t.Errorf("request 1: Method = %q, want POST", req1.Method)
	}
	if req1.Path != "/a" {
		t.Errorf("request 1: Path = %q, want /a", req1.Path)
	}
	if string(req1.Body) != "hello" {
		t.Errorf("request 1: Body = %q, want hello", req1.Body)
	}

	req2, err := parseRequest(reader, io.Discard)
	if err != nil {
		t.Fatalf("request 2: parseRequest() returned error: %v", err)
	}
	if req2.Method != "GET" {
		t.Errorf("request 2: Method = %q, want GET", req2.Method)
	}
	if req2.Path != "/b" {
		t.Errorf("request 2: Path = %q, want /b", req2.Path)
	}
	if len(req2.Body) != 0 {
		t.Errorf("request 2: Body = %q, want empty", req2.Body)
	}

	// Nothing may be left over: the next read is a clean close.
	if _, err := parseRequest(reader, io.Discard); !errors.Is(err, io.EOF) {
		t.Errorf("after both requests: err = %v, want io.EOF", err)
	}
}

func TestParseCleanClose(t *testing.T) {
	reader := bufio.NewReaderSize(strings.NewReader(""), readBufferSize)
	_, err := parseRequest(reader, io.Discard)
	if !errors.Is(err, io.EOF) {
		t.Fatalf("parseRequest() = %v, want io.EOF", err)
	}
}

func TestParseTruncatedBody(t *testing.T) {
	raw := "POST /upload HTTP/1.1\r\n" +
		"Host: localhost\r\n" +
		"Content-Length: 10\r\n\r\n" +
		"abc"

	reader := bufio.NewReaderSize(
		strings.NewReader(raw),
		readBufferSize,
	)

	_, err := parseRequest(reader, io.Discard)

	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("error = %v, want io.ErrUnexpectedEOF", err)
	}

	var pe *parseError
	if errors.As(err, &pe) {
		t.Fatalf("expected non-parseError, got parseError with status %d", pe.Status)
	}
}

func TestParseFragmentedRequest(t *testing.T) {
	request := "POST /upload?source=test HTTP/1.1\r\n" +
		"Host: localhost\r\n" +
		"Content-Length: 5\r\n\r\n" +
		"hello"

	tests := []struct {
		name      string
		chunkSize int
	}{
		{name: "one byte chunks", chunkSize: 1},
		{name: "two byte chunks", chunkSize: 2},
		{name: "three byte chunks", chunkSize: 3},
		{name: "seven byte chunks", chunkSize: 7},
		{name: "64 byte chunks", chunkSize: 64},
		{name: "whole request", chunkSize: len(request)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			serverConn, clientConn := net.Pipe()
			defer serverConn.Close()
			defer clientConn.Close()

			writeErr := make(chan error, 1)

			go func() {
				defer clientConn.Close()

				data := []byte(request)

				for len(data) > 0 {
					n := tc.chunkSize
					if n > len(data) {
						n = len(data)
					}

					written, err := clientConn.Write(data[:n])
					if err != nil {
						writeErr <- err
						return
					}

					data = data[written:]
				}

				writeErr <- nil
			}()

			if err := serverConn.SetDeadline(
				time.Now().Add(3 * time.Second),
			); err != nil {
				t.Fatalf("SetDeadline() error: %v", err)
			}

			reader := bufio.NewReaderSize(
				serverConn,
				readBufferSize,
			)

			req, err := parseRequest(reader, io.Discard)
			if err != nil {
				t.Fatalf("parseRequest() error: %v", err)
			}

			if req.Method != "POST" {
				t.Errorf("Method = %q, want POST", req.Method)
			}

			if req.Path != "/upload" {
				t.Errorf("Path = %q, want /upload", req.Path)
			}

			if req.Query != "source=test" {
				t.Errorf("Query = %q, want source=test", req.Query)
			}

			if req.Version != "HTTP/1.1" {
				t.Errorf("Version = %q, want HTTP/1.1", req.Version)
			}

			if string(req.Body) != "hello" {
				t.Errorf("Body = %q, want hello", string(req.Body))
			}

			if err := <-writeErr; err != nil {
				t.Fatalf("client write error: %v", err)
			}
		})
	}
}

func TestParseExpectContinue(t *testing.T) {
	raw := "POST /upload HTTP/1.1\r\n" +
		"Host: localhost\r\n" +
		"Expect: 100-continue\r\n" +
		"Content-Length: 5\r\n\r\n" +
		"hello"

	reader := bufio.NewReaderSize(
		strings.NewReader(raw),
		readBufferSize,
	)

	var w bytes.Buffer

	req, err := parseRequest(reader, &w)
	if err != nil {
		t.Fatalf("parseRequest() error: %v", err)
	}

	want := "HTTP/1.1 100 Continue\r\n\r\n"
	if w.String() != want {
		t.Errorf("written response = %q, want %q", w.String(), want)
	}

	if string(req.Body) != "hello" {
		t.Errorf("Body = %q, want %q", string(req.Body), "hello")
	}
}

func TestParseExpectContinueTooLarge(t *testing.T) {
	raw := "POST /upload HTTP/1.1\r\n" +
		"Host: localhost\r\n" +
		"Expect: 100-continue\r\n" +
		"Content-Length: 1048577\r\n\r\n"

	reader := bufio.NewReaderSize(
		strings.NewReader(raw),
		readBufferSize,
	)

	var w bytes.Buffer

	_, err := parseRequest(reader, &w)
	if err == nil {
		t.Fatal("expected parse error, got nil")
	}

	gotStatus := statusFromError(t, err)
	if gotStatus != 413 {
		t.Errorf("status = %d, want 413", gotStatus)
	}

	if w.Len() != 0 {
		t.Errorf("writer contains %q, want empty buffer", w.String())
	}
}
