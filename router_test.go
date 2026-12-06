package main

import "testing"

func marker(name string) Handler {
	return func(req *Request) *Response {
		return &Response{Status: 200, Body: []byte(name)}
	}
}

func newTestRouter() *Router {
	r := NewRouter()
	r.Handle("GET", "/hello", marker("get-hello"))
	r.Handle("POST", "/echo", marker("post-echo"))
	r.Handle("POST", "/both", marker("post-both")) // registered out of order on purpose:
	r.Handle("GET", "/both", marker("get-both"))   // Allow must still come out sorted
	return r
}

type routeCase struct {
	name       string
	method     string
	path       string
	wantStatus int
	wantBody   string
	wantAllow  string // "" means: there must be NO Allow header
}

// checkRoute runs one case. t.Helper makes a failure point at the
// caller's line instead of a line inside this function.
func checkRoute(t *testing.T, r *Router, tc routeCase) {
	t.Helper()
	resp := r.Route(&Request{Method: tc.method, Path: tc.path})
	if resp.Status != tc.wantStatus {
		t.Errorf("status = %d, want %d", resp.Status, tc.wantStatus)
	}
	if got := string(resp.Body); got != tc.wantBody {
		t.Errorf("body = %q, want %q", got, tc.wantBody)
	}
	// Reading a nil map is safe and yields "", so this works for
	// responses without headers too.
	if got := resp.Headers["Allow"]; got != tc.wantAllow {
		t.Errorf("Allow = %q, want %q", got, tc.wantAllow)
	}
}

func TestRouterRoute(t *testing.T) {
	r := newTestRouter()

	tests := []routeCase{
		{"GET registered", "GET", "/hello", 200, "get-hello", ""},
		{"HEAD falls back to GET", "HEAD", "/hello", 200, "get-hello", ""},
		{"POST on two-method path", "POST", "/both", 200, "post-both", ""},
		{"wrong method lists GET and HEAD", "DELETE", "/hello", 405, "Method Not Allowed\n", "GET, HEAD"},
		{"no HEAD without GET", "GET", "/echo", 405, "Method Not Allowed\n", "POST"},
		{"Allow is sorted", "DELETE", "/both", 405, "Method Not Allowed\n", "GET, HEAD, POST"},
		{"unknown path", "GET", "/nope", 404, "Not Found\n", ""},
		{"trailing slash is not stripped", "GET", "/hello/", 404, "Not Found\n", ""},
		{"path is case sensitive", "GET", "/HELLO", 404, "Not Found\n", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkRoute(t, r, tc) })
	}
}

func TestRouterFallback(t *testing.T) {
	r := newTestRouter()
	r.SetFallback(marker("fallback"))

	tests := []routeCase{
		{"unknown path uses fallback", "GET", "/unknown", 200, "fallback", ""},
		{"registered path ignores fallback", "GET", "/hello", 200, "get-hello", ""},
		// The path exists, so the answer is 405, not "try the fallback".
		{"wrong method on registered path stays 405", "DELETE", "/hello", 405, "Method Not Allowed\n", "GET, HEAD"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkRoute(t, r, tc) })
	}
}

func TestAllowedMethods(t *testing.T) {
	tests := []struct {
		name    string
		methods []string
		want    string
	}{
		{"GET adds HEAD", []string{"GET"}, "GET, HEAD"},
		{"POST alone", []string{"POST"}, "POST"},
		{"explicit HEAD not duplicated", []string{"HEAD", "GET"}, "GET, HEAD"},
		{"sorted", []string{"PUT", "GET", "DELETE"}, "DELETE, GET, HEAD, PUT"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m := make(map[string]Handler)
			for _, name := range tc.methods {
				m[name] = marker(name)
			}
			if got := allowedMethods(m); got != tc.want {
				t.Errorf("allowedMethods(%v) = %q, want %q", tc.methods, got, tc.want)
			}
		})
	}
}
