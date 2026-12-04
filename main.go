package main

import (
	"log"
	"net"
)

func main() {
	listener, err := net.Listen("tcp", ":8080")
	if err != nil {
		log.Fatalf("failed to start server: %v", err)
	}
	defer listener.Close()
	router := NewRouter()
	router.Handle("GET", "/", HandleHome)
	router.Handle("GET", "/hello", HandleHello)
	router.Handle("POST", "/echo", HandleEcho)

	log.Println("TCP connection is listening to port: 8080...")
	serve(listener, router)
}
