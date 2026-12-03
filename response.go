package main

import (
	"bufio"
	"errors"
	"io"
	"strconv"
	"strings"
)

type Response struct {
	Status     int
	Headers    map[string]string
	Body       []byte
	BodyReader io.Reader
	BodyLen    int64
}

var statusText = map[int]string{
	100: "Continue",
	200: "OK",
	201: "Created",
	204: "No Content",
	304: "Not Modified",
	400: "Bad Request",
	404: "Not Found",
	405: "Method Not Allowed",
	413: "Content Too Large",
	414: "URI Too Long",
	417: "Expectation Failed",
	431: "Request Header Fields Too Large",
	500: "Internal Server Error",
	501: "Not Implemented",
	505: "HTTP Version Not Supported",
}

type responseWriter struct {
	bw        *bufio.Writer
	committed bool
}

func (w *responseWriter) write(req *Request, resp *Response) error {
	if w.committed {
		return errors.New("response already committed")
	}
	if resp.Status == 0 {
		resp.Status = 200
	}

	bodyless := resp.Status == 204 || resp.Status == 304
	head := req != nil && req.Method == "HEAD"

	var bodyReader io.Reader
	var bodyLen int64
	if resp.BodyReader != nil {
		bodyReader = resp.BodyReader
		bodyLen = resp.BodyLen
	} else {
		bodyLen = int64(len(resp.Body))
	}
	defer func() {
		if c, ok := bodyReader.(io.Closer); ok {
			c.Close()
		}
	}()

	headers := make(map[string]string, len(resp.Headers)+2)
	for k, v := range resp.Headers {
		headers[k] = v
	}

	if resp.Status == 204 {
		delete(headers, "Content-Length")
		delete(headers, "Content-Type")
	} else if !bodyless {
		if _, ok := headers["Content-Type"]; !ok {
			headers["Content-Type"] = "text/plain; charset=utf-8"
		}
		if _, ok := headers["Content-Length"]; !ok {
			headers["Content-Length"] = strconv.FormatInt(bodyLen, 10)
		}
	}

	for name, value := range headers {
		if !isToken(name) {
			return errors.New("invalid response header name: " + name)
		}
		if strings.ContainsAny(value, "\r\n\x00") {
			return errors.New("invalid response header value for " + name)
		}
	}

	text, ok := statusText[resp.Status]
	if !ok {
		text = "Unknown Status"
	}

	w.committed = true
	if _, err := w.bw.WriteString("HTTP/1.1 " + strconv.Itoa(resp.Status) + " " + text + "\r\n"); err != nil {
		return err
	}
	for name, value := range headers {
		if _, err := w.bw.WriteString(name + ": " + value + "\r\n"); err != nil {
			return err
		}
	}
	if _, err := w.bw.WriteString("\r\n"); err != nil {
		return err
	}

	if !bodyless && !head {
		if bodyReader != nil {
			if _, err := io.CopyN(w.bw, bodyReader, bodyLen); err != nil {
				return err
			}
		} else if len(resp.Body) > 0 {
			if _, err := w.bw.Write(resp.Body); err != nil {
				return err
			}
		}
	}

	return w.bw.Flush()
}
