package main

import (
	"bufio"
	"errors"
	"io"
	"log"
	"net"
	"strings"
	"syscall"
	"time"
)

// Timeouts are vars, not consts, so tests can shorten them before starting
// a server. Set them only before any connection goroutine starts.
var (
	idleTimeout  = 5 * time.Second  // max wait for the first byte of the next request
	readTimeout  = 10 * time.Second // max time to read one whole request
	writeTimeout = 10 * time.Second // max time to write one response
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
	reader := bufio.NewReaderSize(conn, readBufferSize)
	bw := bufio.NewWriter(conn)

	for {
		// Fresh per-request state: committed starts false for each response.
		rw := &responseWriter{bw: bw}

		// Idle phase: wait for the first byte of the next request.
		conn.SetReadDeadline(time.Now().Add(idleTimeout))
		if _, err := reader.Peek(1); err != nil {
			if !isQuietErr(err) {
				log.Printf("error waiting for request from %s: %v", clientAddr, err)
			}
			return
		}

		// Request phase: a byte arrived. The write deadline also covers the
		// interim "100 Continue" that parseRequest may write.
		conn.SetReadDeadline(time.Now().Add(readTimeout))
		conn.SetWriteDeadline(time.Now().Add(writeTimeout))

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
				if werr := rw.write(nil, resp); werr != nil && !isQuietErr(werr) {
					log.Printf("error writing response to %s: %v", clientAddr, werr)
				}
				return
			}
			if !isQuietErr(err) {
				log.Printf("error reading from %s: %v", clientAddr, err)
			}
			return // aborted request: close without replying
		}
		log.Printf("%s %s %s", req.Method, req.Path, req.Version)

		if closeConn := serveRequest(rw, req, router, conn, clientAddr); closeConn {
			return
		}
	}
}

// serveRequest runs the handler and writes its response. It is a separate
// function so its deferred recover runs once per request, not once per
// connection. It reports whether the connection must be closed.
func serveRequest(rw *responseWriter, req *Request, router *Router, conn net.Conn, clientAddr string) (closeConn bool) {
	defer func() {
		if v := recover(); v != nil {
			log.Printf("panic serving %s %s for %s: %v", req.Method, req.Path, clientAddr, v)
			closeConn = true // named result: the caller sees true even after a panic
			if !rw.committed {
				resp := &Response{
					Status:  500,
					Headers: map[string]string{"Connection": "close"},
					Body:    []byte("Internal Server Error\n"),
				}
				if werr := rw.write(req, resp); werr != nil && !isQuietErr(werr) {
					log.Printf("error writing 500 to %s: %v", clientAddr, werr)
				}
			}
			// Already committed: a second status line would corrupt the
			// stream, so just close.
		}
	}()

	resp := router.Route(req)
	closeAfter := shouldClose(req)
	setConnectionHeader(resp, req, closeAfter)

	// Fresh write deadline: handler time must not eat into the write budget.
	conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	if werr := rw.write(req, resp); werr != nil {
		if !isQuietErr(werr) {
			log.Printf("error writing response to %s: %v", clientAddr, werr)
		}
		// Nothing reached the wire yet (e.g. an invalid header): a clean
		// 500 is still possible.
		if !rw.committed {
			fallback := &Response{
				Status:  500,
				Headers: map[string]string{"Connection": "close"},
				Body:    []byte("Internal Server Error\n"),
			}
			if ferr := rw.write(req, fallback); ferr != nil && !isQuietErr(ferr) {
				log.Printf("error writing 500 to %s: %v", clientAddr, ferr)
			}
		}
		return true // after any write error the framing can't be trusted
	}
	return closeAfter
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

// isQuietErr reports errors that just mean "the client went away": these
// end the connection without being logged as server problems.
func isQuietErr(err error) bool {
	if errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, net.ErrClosed) ||
		errors.Is(err, syscall.ECONNRESET) || // peer reset the connection
		errors.Is(err, syscall.EPIPE) { // wrote to a connection the peer closed
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
