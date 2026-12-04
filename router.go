package main

type Handler func(*Request) *Response

type Router struct {
	handlers map[string]Handler
}

func NewRouter() *Router {
	return &Router{
		handlers: make(map[string]Handler),
	}
}

func (r *Router) Handle(method, path string, h Handler) {
	key := method + " " + path
	r.handlers[key] = h
}

func (r *Router) Route(req *Request) *Response {
	key := req.Method + " " + req.Path

	if handler, ok := r.handlers[key]; ok {
		return handler(req)
	}

	if req.Method == "HEAD" {
		key = "GET " + req.Path

		if handler, ok := r.handlers[key]; ok {
			return handler(req)
		}
	}
	return &Response{Status: 404, Body: []byte("Not Found\n")}
}