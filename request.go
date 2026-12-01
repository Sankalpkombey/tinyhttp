package main

import (
	"bufio"
	"bytes"
	"errors"
	"io"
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

	return &Request{
		Method:  method,
		Path:    path,
		Query:   query,
		Version: version,
		Headers: make(map[string]string),
	}, nil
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
