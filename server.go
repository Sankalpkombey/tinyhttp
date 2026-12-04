package main

import (
	"bufio"
	"errors"
	"io"
	"log"
	"net"
	"time"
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

	reader := bufio.NewReaderSize(conn, 8192)
	rw := &responseWriter{bw: bufio.NewWriter(conn)}

	req, err := parseRequest(reader, conn)
	if err != nil {
		var pe *parseError
		if errors.As(err, &pe) {
			log.Printf("parse error from %s: status=%d: %s", clientAddr, pe.Status, pe.Message)
			resp := &Response{Status: pe.Status, Body: []byte(pe.Message + "\n")}
			if werr := rw.write(req, resp); werr != nil {
				log.Printf("error writing response to %s: %v", clientAddr, werr)
			}
			return
		}
		if errors.Is(err, io.EOF) {
			log.Printf("client %s disconnected", clientAddr)
			return
		}
		log.Printf("error reading from %s: %v", clientAddr, err)
		return
	}

	log.Printf("parsed request: method=%s path=%s query=%s version=%s headers=%v body=%q",
		req.Method, req.Path, req.Query, req.Version, req.Headers, req.Body)

	resp := router.Route(req)
	if werr := rw.write(req, resp); werr != nil {
		log.Printf("error writing response to %s: %v", clientAddr, werr)
		// If nothing reached the wire yet (e.g. a handler set an invalid
		// header), we can still send a clean 500 instead of silence.
		if !rw.committed {
			fallback := &Response{Status: 500, Body: []byte("Internal Server Error\n")}
			if ferr := rw.write(req, fallback); ferr != nil {
				log.Printf("error writing 500 to %s: %v", clientAddr, ferr)
			}
		}
	}
}
