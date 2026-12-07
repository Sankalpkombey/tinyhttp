package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"
)

type Request struct {
	Method  string
	Path    string
	Query   string
	Version string
	Headers map[string]string
	Body    []byte
}

type parseError struct {
	Status  int
	Message string
}

func (e *parseError) Error() string {
	return e.Message
}

const (
	readBufferSize = 8192
	maxHeaderCount = 100
	maxHeaderBytes = 16 * 1024
	maxBodyBytes   = 1 << 20
)

func parseRequest(r *bufio.Reader, w io.Writer) (*Request, error) {
	raw, err := r.ReadSlice('\n')
	if errors.Is(err, bufio.ErrBufferFull) {
		return nil, &parseError{Status: 414, Message: "request line too long"}
	}
	if err != nil {
		return nil, err
	}

	line := append([]byte(nil), raw...)
	if !bytes.HasSuffix(line, []byte("\r\n")) {
		return nil, &parseError{Status: 400, Message: "request line must end with CRLF"}
	}
	line = line[:len(line)-2]

	parts := strings.Split(string(line), " ")
	if len(parts) != 3 {
		return nil, &parseError{Status: 400, Message: "malformed request line"}
	}

	method, target, version := parts[0], parts[1], parts[2]
	if !isUpperToken(method) {
		return nil, &parseError{Status: 400, Message: "invalid method"}
	}
	if method == "CONNECT" {
		return nil, &parseError{Status: 501, Message: "CONNECT not supported"}
	}
	if !strings.HasPrefix(target, "/") {
		return nil, &parseError{Status: 400, Message: "invalid request target"}
	}

	path, query := target, ""
	if i := strings.IndexByte(target, '?'); i >= 0 {
		path, query = target[:i], target[i+1:]
	}

	if !validVersion(version) {
		return nil, &parseError{Status: 400, Message: "malformed HTTP version"}
	}
	if version != "HTTP/1.1" && version != "HTTP/1.0" {
		return nil, &parseError{Status: 505, Message: "HTTP version not supported"}
	}

	req := &Request{
		Method:  method,
		Path:    path,
		Query:   query,
		Version: version,
		Headers: make(map[string]string),
	}

	count, totalBytes := 0, 0
	for {
		raw, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			return nil, &parseError{Status: 431, Message: "header line too long"}
		}
		if err != nil {
			return nil, err
		}
		totalBytes += len(raw)
		if totalBytes > maxHeaderBytes {
			return nil, &parseError{Status: 431, Message: "headers too large"}
		}

		line := append([]byte(nil), raw...)
		if !bytes.HasSuffix(line, []byte("\r\n")) {
			return nil, &parseError{Status: 400, Message: "header line must end with CRLF"}
		}
		line = line[:len(line)-2]

		if len(line) == 0 {
			break
		}
		if count >= maxHeaderCount {
			return nil, &parseError{Status: 431, Message: "too many headers"}
		}
		if line[0] == ' ' || line[0] == '\t' {
			return nil, &parseError{Status: 400, Message: "obsolete line folding"}
		}

		i := bytes.IndexByte(line, ':')
		if i <= 0 {
			return nil, &parseError{Status: 400, Message: "malformed header line"}
		}
		name := string(line[:i])
		value := strings.Trim(string(line[i+1:]), " \t")

		if !isToken(name) {
			return nil, &parseError{Status: 400, Message: "invalid header name"}
		}
		for j := 0; j < len(value); j++ {
			if value[j] == '\x00' || value[j] == '\r' || value[j] == '\n' {
				return nil, &parseError{Status: 400, Message: "invalid header value"}
			}
		}

		name = strings.ToLower(name)
		if old, ok := req.Headers[name]; ok {
			if name == "host" || name == "content-length" {
				return nil, &parseError{Status: 400, Message: "duplicate header: " + name}
			}
			req.Headers[name] = old + ", " + value
		} else {
			req.Headers[name] = value
		}
		count++
	}

	if req.Version == "HTTP/1.1" {
		if _, ok := req.Headers["host"]; !ok {
			return nil, &parseError{Status: 400, Message: "missing Host header"}
		}
	}

	_, hasTE := req.Headers["transfer-encoding"]
	cl, hasCL := req.Headers["content-length"]

	if hasTE {
		if hasCL {
			return nil, &parseError{Status: 400, Message: "Transfer-Encoding with Content-Length"}
		}
		return nil, &parseError{Status: 501, Message: "Transfer-Encoding not supported"}
	}

	expect, hasExpect := req.Headers["expect"]
	if hasExpect && !strings.EqualFold(expect, "100-continue") {
		return nil, &parseError{Status: 417, Message: "unsupported Expect header"}
	}

	if !hasCL {
		return req, nil
	}

	for i := 0; i < len(cl); i++ {
		if cl[i] < '0' || cl[i] > '9' {
			return nil, &parseError{Status: 400, Message: "invalid Content-Length"}
		}
	}
	n, err := strconv.ParseInt(cl, 10, 64)
	if err != nil {
		return nil, &parseError{Status: 400, Message: "invalid Content-Length"}
	}
	if n > maxBodyBytes {
		return nil, &parseError{Status: 413, Message: "request body too large"}
	}

	if hasExpect {
		if _, err := io.WriteString(w, "HTTP/1.1 100 Continue\r\n\r\n"); err != nil {
			return nil, err
		}
	}

	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	req.Body = body
	return req, nil
}

func isToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || strings.IndexByte("!#$%&'*+-.^_`|~", c) >= 0
		if !ok {
			return false
		}
	}
	return true
}

func isUpperToken(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'A' || s[i] > 'Z' {
			return false
		}
	}
	return true
}

func validVersion(v string) bool {
	if !strings.HasPrefix(v, "HTTP/") {
		return false
	}
	major, minor, ok := strings.Cut(strings.TrimPrefix(v, "HTTP/"), ".")
	if !ok || major == "" || minor == "" {
		return false
	}
	for _, part := range []string{major, minor} {
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return false
			}
		}
	}
	return true
}
