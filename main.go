package main

import (
	"log"
	"net"
)

func main() {
	static, err := NewStaticServer("public")
	if err != nil {
		log.Fatalf("failed to resolve static root: %v", err)
	}

	router := NewRouter()
	router.Handle("GET", "/hello", HandleHello)
	router.Handle("POST", "/echo", HandleEcho)
	// Any path without a route (including "/") is served from public/.
	router.SetFallback(static.Serve)

	listener, err := net.Listen("tcp", ":8080")
	if err != nil {
		log.Fatalf("failed to start server: %v", err)
	}
	defer listener.Close()

	log.Println("TCP connection is listening to port: 8080...")
	serve(listener, router)
}
