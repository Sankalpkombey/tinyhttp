package main

import (
	"errors"
	"io"
	"log"
	"net"
	"time"
)

func main() {

	listener, err := net.Listen("tcp", ":8080")
	if err != nil {
		log.Fatalf("failed to start server: %v", err)
	}
	defer listener.Close()

	log.Println("TCP connection is listening to port: 8080...")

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
				time.Sleep(100 * time.Millisecond) // Sleep briefly before retrying
				continue
			}
			log.Println("accept error:", err)
			time.Sleep(100 * time.Millisecond) // avoid hot-looping on persistent errors
			continue
		}
		go handleConn(conn)
	}
}

func handleConn(conn net.Conn) {
	defer conn.Close()

	clientAddr := conn.RemoteAddr().String()
	log.Printf("client connected: %s", clientAddr)
	buf := make([]byte, 1024)

	for {
		n, err := conn.Read(buf)
		if n > 0 {
			_, werr := conn.Write(buf[:n]) // Echo back the received data
			if werr != nil {
				log.Printf("error writing to %s: %v", clientAddr, werr)
				return
			}
			log.Printf("received data from %s: %s", clientAddr, string(buf[:n]))
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				log.Printf("client %s disconnected", clientAddr)
			} else {
				log.Printf("error reading from %s: %v", clientAddr, err)
			}
			return
		}
	}
}
