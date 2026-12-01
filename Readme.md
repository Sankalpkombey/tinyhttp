# tinyHTTP : HTTP 1.1 in Go

tinyHTTP is a learning-focused project to understand how web servers work internally by implementing the HTTP/1.1 protocol without relying on Go's built-in net/http package.

Instead of using existing abstractions, the goal is to build the core components ourselves — from accepting TCP connections and parsing raw HTTP requests to routing requests and writing HTTP responses.