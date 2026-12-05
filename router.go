package main

import (
	"sort"
	"strings"
)

type Handler func(*Request) *Response

// Router maps path -> method -> handler.
// Keying by path first lets one lookup answer "does this path exist?",
// which is what separates a 404 from a 405.
type Router struct {
	routes   map[string]map[string]Handler
	fallback Handler // optional fallback for unregistered paths
}

func NewRouter() *Router {
	return &Router{routes: make(map[string]map[string]Handler)}
}

func (r *Router) Handle(method, path string, h Handler) {
	methods, ok := r.routes[path]
	if !ok {
		// The inner map starts out nil; writing to a nil map panics.
		methods = make(map[string]Handler)
		r.routes[path] = methods
	}
	methods[method] = h
}

func (r *Router) Route(req *Request) *Response {
	methods, ok := r.routes[req.Path]
	if !ok {
		if r.fallback != nil {
			return r.fallback(req)
		}
		return &Response{Status: 404, Body: []byte("Not Found\n")}
	}

	if h, ok := methods[req.Method]; ok {
		return h(req)
	}

	// HEAD reuses the GET handler; responseWriter drops the body for HEAD.
	if req.Method == "HEAD" {
		if h, ok := methods["GET"]; ok {
			return h(req)
		}
	}

	return &Response{
		Status:  405,
		Headers: map[string]string{"Allow": allowedMethods(methods)},
		Body:    []byte("Method Not Allowed\n"),
	}
}

func (r *Router) SetFallback(h Handler) {
	r.fallback = h
}

// allowedMethods builds the Allow header value: registered methods,
// plus HEAD whenever GET exists, sorted and comma-separated.
func allowedMethods(methods map[string]Handler) string {
	list := make([]string, 0, len(methods)+1)
	for m := range methods {
		list = append(list, m)
	}
	if _, hasGet := methods["GET"]; hasGet {
		if _, hasHead := methods["HEAD"]; !hasHead {
			list = append(list, "HEAD")
		}
	}
	sort.Strings(list) // map iteration order is random; sort for a stable header
	return strings.Join(list, ", ")
}
