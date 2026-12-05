package main

import (
	"bufio"
	"errors"
	"io"
	"log"
	"net"
	"strings"
	"time"
)

const (
	idleTimeout  = 5 * time.Second
	readTimeout  = 10 * time.Second
	writeTimeout = 10 * time.Second 
)

func serve(listener net.Listener, router *Router) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				log.Println("listener closed, stopping accept loop")
				return
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				log.Println("accept timeout, continuing")
				time.Sleep(100 * time.Millisecond)
				continue
			}
			log.Println("accept error:", err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		go handleConn(conn, router)
	}
}

func handleConn(conn net.Conn, router *Router) {
	defer conn.Close()

	clientAddr := conn.RemoteAddr().String()
	log.Printf("client connected: %s", clientAddr)

	// One reader and one writer for the whole connection: bytes of a
	// pipelined request may already sit in their buffers.
	reader := bufio.NewReaderSize(conn, 8192)
	bw := bufio.NewWriter(conn)

	for {
		// Fresh per-request state: committed starts false for each response.
		rw := &responseWriter{bw: bw}

		// Idle phase: wait for the first byte of the next request.
		conn.SetReadDeadline(time.Now().Add(idleTimeout))
		if _, err := reader.Peek(1); err != nil {
			return
		}

		// Request phase: a byte arrived, allow time for the whole request.
		conn.SetReadDeadline(time.Now().Add(readTimeout))
		req, err := parseRequest(reader, conn)
		if err != nil {
			var pe *parseError
			if errors.As(err, &pe) {
				log.Printf("parse error from %s: status=%d: %s", clientAddr, pe.Status, pe.Message)
				// The rest of the input can't be trusted: answer and close.
				resp := &Response{
					Status:  pe.Status,
					Headers: map[string]string{"Connection": "close"},
					Body:    []byte(pe.Message + "\n"),
				}
				conn.SetWriteDeadline(time.Now().Add(writeTimeout))
				if werr := rw.write(nil, resp); werr != nil {
					log.Printf("error writing response to %s: %v", clientAddr, werr)
				}
				return
			}
			if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
				log.Printf("error reading from %s: %v", clientAddr, err)
			}
			return // aborted request: close without replying
		}
		log.Printf("%s %s %s", req.Method, req.Path, req.Version)

		resp := router.Route(req)
		closeAfter := shouldClose(req)
		setConnectionHeader(resp, req, closeAfter)

		conn.SetWriteDeadline(time.Now().Add(writeTimeout))
		if werr := rw.write(req, resp); werr != nil {
			log.Printf("error writing response to %s: %v", clientAddr, werr)
			// Nothing reached the wire yet (e.g. an invalid header): a clean
			// 500 is still possible.
			if !rw.committed {
				fallback := &Response{
					Status:  500,
					Headers: map[string]string{"Connection": "close"},
					Body:    []byte("Internal Server Error\n"),
				}
				if ferr := rw.write(req, fallback); ferr != nil {
					log.Printf("error writing 500 to %s: %v", clientAddr, ferr)
				}
			}
			return // after any write error the framing can't be trusted
		}

		if closeAfter {
			return
		}
	}
}

// setConnectionHeader tells the client whether this connection stays open.
func setConnectionHeader(resp *Response, req *Request, closeAfter bool) {
	if resp.Headers == nil {
		resp.Headers = make(map[string]string) // writing to a nil map panics
	}
	if closeAfter {
		resp.Headers["Connection"] = "close"
	} else if req.Version == "HTTP/1.0" {
		resp.Headers["Connection"] = "keep-alive"
	}
}

// shouldClose decides persistence from the version and Connection tokens.
func shouldClose(req *Request) bool {
	hasClose, hasKeepAlive := false, false
	for _, t := range strings.Split(req.Headers["connection"], ",") {
		t = strings.TrimSpace(t)
		if strings.EqualFold(t, "close") {
			hasClose = true
		}
		if strings.EqualFold(t, "keep-alive") {
			hasKeepAlive = true
		}
	}
	if hasClose {
		return true
	}
	if req.Version == "HTTP/1.0" {
		return !hasKeepAlive
	}
	return false
}
