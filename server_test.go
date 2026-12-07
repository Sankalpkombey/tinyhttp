package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// TestMain runs once, before any test. The timeout vars are written here and
// only here: connection goroutines from earlier tests may still be running
// and reading them, so changing them inside a test would be a data race.
func TestMain(m *testing.M) {
	idleTimeout = 300 * time.Millisecond
	readTimeout = 2 * time.Second
	writeTimeout = 2 * time.Second
	log.SetOutput(io.Discard) // keep per-request server logs out of test output
	os.Exit(m.Run())
}


func newServerTestRouter() *Router {
	r := NewRouter()
	r.Handle("GET", "/hello", func(*Request) *Response {
		return &Response{Status: 200, Body: []byte("hello")}
	})
	r.Handle("POST", "/echo", func(req *Request) *Response {
		return &Response{Status: 200, Body: req.Body}
	})
	r.Handle("GET", "/panic", func(*Request) *Response {
		panic("boom")
	})
	return r
}

// startServer runs the real accept loop on a free port and returns its address.
func startServer(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0") // port 0: the OS picks a free one
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go serve(l, newServerTestRouter())
	t.Cleanup(func() { l.Close() }) // serve sees net.ErrClosed and returns
	return l.Addr().String()
}

// dialConn opens a client connection with a deadline, so a server bug shows
// up as a timeout error instead of a hung test. It returns an error rather
// than calling t.Fatalf, so the concurrency goroutines can use it too.
func dialConn(addr string) (net.Conn, *bufio.Reader, error) {
	c, err := net.Dial("tcp", addr)
	if err != nil {
		return nil, nil, err
	}
	c.SetDeadline(time.Now().Add(10 * time.Second))
	// ONE reader per connection, reused for every response: pipelined
	// responses may arrive together in a single read.
	return c, bufio.NewReader(c), nil
}

func dial(t *testing.T, addr string) (net.Conn, *bufio.Reader) {
	t.Helper()
	c, r, err := dialConn(addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { c.Close() })
	return c, r
}

func send(t *testing.T, c net.Conn, raw string) {
	t.Helper()
	if _, err := io.WriteString(c, raw); err != nil {
		t.Fatalf("write request: %v", err)
	}
}

func get(path string) string {
	return "GET " + path + " HTTP/1.1\r\nHost: test\r\n\r\n"
}

func post(path, body string) string {
	return fmt.Sprintf("POST %s HTTP/1.1\r\nHost: test\r\nContent-Length: %d\r\n\r\n%s",
		path, len(body), body)
}

type response struct {
	status  int
	headers map[string]string // names lowercased, like the request parser does
	body    string
}

// readResp is the client-side mirror of the server: status line, headers up
// to the blank line, then exactly Content-Length body bytes.
func readResp(r *bufio.Reader, head bool) (response, error) {
	line, err := readLine(r)
	if err != nil {
		return response{}, err
	}
	parts := strings.SplitN(line, " ", 3) // "HTTP/1.1" "200" "OK"
	if len(parts) < 3 || parts[0] != "HTTP/1.1" {
		return response{}, fmt.Errorf("bad status line %q", line)
	}
	status, err := strconv.Atoi(parts[1])
	if err != nil {
		return response{}, fmt.Errorf("bad status code in %q", line)
	}

	resp := response{status: status, headers: map[string]string{}}
	for {
		line, err := readLine(r)
		if err != nil {
			return response{}, fmt.Errorf("reading headers: %w", err)
		}
		if line == "" {
			break
		}
		name, value, ok := strings.Cut(line, ": ")
		if !ok {
			return response{}, fmt.Errorf("bad header line %q", line)
		}
		resp.headers[strings.ToLower(name)] = value
	}

	// No body for HEAD, 1xx (e.g. 100 Continue), 204 or 304.
	if head || status/100 == 1 || status == 204 || status == 304 {
		return resp, nil
	}
	cl, ok := resp.headers["content-length"]
	if !ok {
		return response{}, errors.New("response has no Content-Length")
	}
	n, err := strconv.Atoi(cl)
	if err != nil || n < 0 {
		return response{}, fmt.Errorf("bad Content-Length %q", cl)
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(r, body); err != nil {
		return response{}, fmt.Errorf("reading body: %w", err)
	}
	resp.body = string(body)
	return resp, nil
}

// readLine reads one CRLF-terminated line and strips the CRLF.
func readLine(r *bufio.Reader) (string, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(line, "\r\n") {
		return "", fmt.Errorf("line not terminated by CRLF: %q", line)
	}
	return strings.TrimSuffix(line, "\r\n"), nil
}

func readResponse(t *testing.T, r *bufio.Reader, head bool) response {
	t.Helper()
	resp, err := readResp(r, head)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	return resp
}

// expectClosed proves the server closed the connection: the next read must
// hit end-of-stream. A timeout here means the server kept it open.
func expectClosed(t *testing.T, r *bufio.Reader) {
	t.Helper()
	_, err := r.ReadByte()
	// A reset also means "closed": the kernel sends RST instead of FIN when
	// the server closes with unread client bytes still queued.
	if errors.Is(err, io.EOF) || errors.Is(err, syscall.ECONNRESET) {
		return
	}
	t.Fatalf("expected server to close the connection, got err = %v", err)
}

func expectOK(t *testing.T, resp response, wantBody string) {
	t.Helper()
	if resp.status != 200 {
		t.Errorf("status = %d, want 200", resp.status)
	}
	if resp.body != wantBody {
		t.Errorf("body = %q, want %q", resp.body, wantBody)
	}
}

// ---------- tests ----------

func TestServerKeepAlive(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	for i := range 3 {
		send(t, c, get("/hello"))
		resp := readResponse(t, r, false)
		expectOK(t, resp, "hello")
		if got := resp.headers["connection"]; got == "close" {
			t.Fatalf("request %d: Connection = close, want the connection kept open", i+1)
		}
	}
}

func TestServerConnectionClose(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	send(t, c, "GET /hello HTTP/1.1\r\nHost: test\r\nConnection: close\r\n\r\n")
	resp := readResponse(t, r, false)
	expectOK(t, resp, "hello")
	if got := resp.headers["connection"]; got != "close" {
		t.Errorf("Connection = %q, want close", got)
	}
	expectClosed(t, r)
}

func TestServerHTTP10ClosesByDefault(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	send(t, c, "GET /hello HTTP/1.0\r\n\r\n") // no Host needed in 1.0
	resp := readResponse(t, r, false)
	expectOK(t, resp, "hello")
	if got := resp.headers["connection"]; got != "close" {
		t.Errorf("Connection = %q, want close", got)
	}
	expectClosed(t, r)
}

func TestServerHTTP10KeepAlive(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	for i := range 2 {
		send(t, c, "GET /hello HTTP/1.0\r\nConnection: keep-alive\r\n\r\n")
		resp := readResponse(t, r, false)
		expectOK(t, resp, "hello")
		if got := resp.headers["connection"]; got != "keep-alive" {
			t.Fatalf("request %d: Connection = %q, want keep-alive", i+1, got)
		}
	}
}

func TestServerPipelining(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	// Three requests in ONE write: the server's reader receives them together.
	send(t, c, get("/hello")+post("/echo", "abc")+get("/hello"))

	expectOK(t, readResponse(t, r, false), "hello")
	expectOK(t, readResponse(t, r, false), "abc") // order must be preserved
	expectOK(t, readResponse(t, r, false), "hello")
}

func TestServerHEADSendsNoBody(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	// If HEAD leaked even one body byte, the GET response after it would be
	// misparsed. So a clean second response proves the body was zero bytes.
	send(t, c, "HEAD /hello HTTP/1.1\r\nHost: test\r\n\r\n"+get("/hello"))

	head := readResponse(t, r, true)
	if head.status != 200 || head.headers["content-length"] != "5" {
		t.Errorf("HEAD: status %d, Content-Length %q; want 200 and 5",
			head.status, head.headers["content-length"])
	}
	expectOK(t, readResponse(t, r, false), "hello")
}

func TestServerExpectContinue(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	// Send headers only, wait for the interim 100, then send the body.
	send(t, c, "POST /echo HTTP/1.1\r\nHost: test\r\nExpect: 100-continue\r\nContent-Length: 4\r\n\r\n")
	if interim := readResponse(t, r, false); interim.status != 100 {
		t.Fatalf("interim status = %d, want 100", interim.status)
	}
	send(t, c, "ping")
	expectOK(t, readResponse(t, r, false), "ping")
}

func TestServerIdleTimeout(t *testing.T) {
	addr := startServer(t)
	_, r := dial(t, addr)

	start := time.Now()
	expectClosed(t, r) // send nothing; the server must give up on us
	elapsed := time.Since(start)

	// Timers aren't exact: assert a range, not a value.
	if elapsed < idleTimeout/2 || elapsed > 3*time.Second {
		t.Errorf("closed after %v, want about %v", elapsed, idleTimeout)
	}
}

func TestServerParseErrorClosesConnection(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	// A request without Host, then a valid one, in a single write.
	send(t, c, "GET /hello HTTP/1.1\r\n\r\n"+get("/hello"))

	resp := readResponse(t, r, false)
	if resp.status != 400 {
		t.Errorf("status = %d, want 400", resp.status)
	}
	if got := resp.headers["connection"]; got != "close" {
		t.Errorf("Connection = %q, want close", got)
	}
	// The valid request after the bad one must never be answered.
	expectClosed(t, r)
}

func TestServerSurvivesMidRequestDisconnect(t *testing.T) {
	addr := startServer(t)

	for _, partial := range []string{
		"GET /hel", // cut inside the request line
		"POST /echo HTTP/1.1\r\nHost: test\r\nContent-Length: 10\r\n\r\nabc", // cut inside the body
	} {
		c, _ := dial(t, addr)
		send(t, c, partial)
		c.Close()
	}

	// The server must still serve new clients normally.
	c, r := dial(t, addr)
	send(t, c, get("/hello"))
	expectOK(t, readResponse(t, r, false), "hello")
}

func TestServerRecoversFromPanic(t *testing.T) {
	addr := startServer(t)
	c, r := dial(t, addr)

	send(t, c, get("/panic"))
	resp := readResponse(t, r, false)
	if resp.status != 500 {
		t.Errorf("status = %d, want 500", resp.status)
	}
	if got := resp.headers["connection"]; got != "close" {
		t.Errorf("Connection = %q, want close", got)
	}
	expectClosed(t, r)

	// The process survived: a fresh connection works.
	c2, r2 := dial(t, addr)
	send(t, c2, get("/hello"))
	expectOK(t, readResponse(t, r2, false), "hello")
}

func TestServerConcurrentClients(t *testing.T) {
	const clients, requestsEach = 50, 20
	addr := startServer(t)

	var wg sync.WaitGroup
	for i := range clients {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// No t.Fatalf in here: it may only be called from the test's own
			// goroutine. Report with t.Errorf and stop this client.
			c, r, err := dialConn(addr)
			if err != nil {
				t.Errorf("client %d: dial: %v", i, err)
				return
			}
			defer c.Close()

			for j := range requestsEach {
				// A unique body per request: proves responses never get
				// mixed up between connections or between requests.
				want := fmt.Sprintf("client-%d-request-%d", i, j)
				if _, err := io.WriteString(c, post("/echo", want)); err != nil {
					t.Errorf("client %d request %d: write: %v", i, j, err)
					return
				}
				resp, err := readResp(r, false)
				if err != nil {
					t.Errorf("client %d request %d: read: %v", i, j, err)
					return
				}
				if resp.status != 200 || resp.body != want {
					t.Errorf("client %d request %d: got %d %q, want 200 %q",
						i, j, resp.status, resp.body, want)
					return
				}
			}
		}()
	}
	wg.Wait() // block until every client goroutine has called Done
}
