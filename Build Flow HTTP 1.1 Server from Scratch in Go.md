# Build Flow: HTTP/1.1 Server from Scratch in Go

*Step-by-step build flow for a medium-scope HTTP/1.1 server on raw TCP sockets, with no net/http.*

## Ground rules

- **No `net/http`**, no third-party modules, and no `net/http/httptest` in tests. Allowed standard-library packages: `net`, `bufio`, `io`, `os`, `strings`, `strconv`, `time`, `sync`, `sort`, `bytes`, `path/filepath`, `net/url` (only for `PathUnescape`), plus `fmt`, `errors`, and `testing`.
- Check imports at any time with `grep -rn '"net/http' --include='*.go' .`, which must print nothing.
- Run everything with `go run -race .` and `go test -race ./...`. The race detector needs cgo, so install a C compiler first (on Arch: sudo pacman -S base-devel).
- Finish and verify each step before starting the next, and commit after each one.
- Out of scope: chunked encoding, TLS, HTTP/2, WebSockets, CONNECT (see Protocol scope and the stretch goals).

## Protocol scope

Anything not listed as supported is rejected with the status shown. After any response sent before the request body was fully read, the server closes the connection.

| Case | Behaviour |
| --- | --- |
| HTTP versions | `HTTP/1.1` and `HTTP/1.0` accepted. Another well-formed `HTTP/x.y` gets 505, anything malformed gets 400. |
| Methods | `GET`, `HEAD`, `POST` are routed. Other valid method names get 405 on a known path and 404 otherwise. `CONNECT` gets 501. |
| Request target | Only the `/path?query` form. Anything else gets 400. |
| `Host` header | Required for HTTP/1.1 and must appear once, otherwise 400. Optional for HTTP/1.0. |
| Header syntax | CRLF line endings, token names, and no space before the colon. Violations and folded header lines get 400. |
| `Content-Length` | One header only, digits only. Duplicates or bad values get 400, values over 1 MB get 413. No header means an empty body. |
| `Transfer-Encoding` | Never supported, including `chunked`: 501. Together with `Content-Length`: 400. |
| `Expect` | `100-continue` gets an interim `100 Continue`. Any other value gets 417. |
| Size limits | Request line over 8 KB gets 414. More than 100 headers or over 16 KB of headers gets 431. |
| `Upgrade` (WebSockets) | Ignored. The request is served as plain HTTP and the server never sends 101. |
| TLS and HTTP/2 | Not supported. A TLS handshake or an `HTTP/2.0` request line gets an error status or a closed connection. |

## Setup

1. Install Go with sudo pacman -S go (Arch packages a current release), open a new shell if needed, and check `go version`.
2. Install the official Go extension in VS Code and accept "Install all tools".
3. Create the module: `mkdir httpserver && cd httpserver && go mod init httpserver`.
4. Create the files below, each starting with `package main`.
5. Learn the daily commands: `go run .`, `go build`, `go fmt ./...`, `go vet ./...`, `go test ./...`, `go run -race .`.

```
httpserver/
  main.go      starts the listener
  server.go    accept loop, per-connection handler
  request.go   Request struct and parseRequest
  response.go  Response struct and writer
  router.go    route table
  static.go    file serving, MIME types
  *_test.go    unit and server tests (Step 8)
  public/      files to serve (add an index.html)
```

## Step 1: TCP echo server

Goal: accept many connections at once and send back whatever each one writes.

- Call `net.Listen("tcp", ":8080")` in `main.go` and loop on `listener.Accept()`.
- If `Accept` fails, check whether the error is temporary (`errors.As` to `net.Error`): log it, sleep briefly, and continue. Exit the loop only when the listener itself is closed (`errors.Is(err, net.ErrClosed)`).
- Start `go handle(conn)` for every accepted connection so one slow client cannot block the others.
- In `handle`, `defer conn.Close()`, then loop on `n, err := conn.Read(buf)`. Process `buf[:n]` before looking at `err`, because `Read` can return data and an error together.
- Write the bytes back and check the write error. `net.Conn.Write` returns a non-nil error whenever it writes fewer bytes than requested, so you need no retry loop, but you must stop on the first write error.
- Treat `io.EOF` as a clean disconnect. Treat other read errors (connection reset, timeout, closed connection) as that client's problem: log briefly and return without affecting the server.
- Log each connect and disconnect with the remote address.

Verify: connect with `curl localhost:8080` or a telnet or netcat client, type text, and see it echoed. Open two clients at once, then kill one abruptly and confirm the server logs the disconnect and keeps serving the other.

Watch for: forgetting `defer conn.Close()` leaks connections, and ignoring the error from `Read` hides the disconnect signal (`io.EOF`).

## Step 2: Look at raw HTTP

Goal: see exactly what a browser and `curl` send before writing any parser.

- Change `handle` to print the raw bytes it receives, using `%q` so `\r\n` stays visible.
- Hit `http://localhost:8080/hello` in a browser, then run `curl -v http://localhost:8080/hello` and `curl -X POST -d "hi" http://localhost:8080/x`.
- Write down the structure: request line, header lines, blank line, optional body.

Verify: you can point at the method, path, version, a header, and the blank line in the output, and say why a POST differs from a GET.

Watch for: the browser hangs waiting for a reply, which is expected because you are not responding yet. Also note it may send a second request for `/favicon.ico`.

## Step 3: Parse requests

Goal: turn the byte stream into a `Request` struct.

- Define `Request` with `Method`, `Path`, `Query`, `Version`, `Headers map[string]string`, and `Body []byte`. Split the target at the first `?` into `Path` and `Query`.
- Wrap the connection in `bufio.NewReaderSize(conn, 8192)` and write `parseRequest(r *bufio.Reader, w io.Writer) (*Request, error)` in `request.go`. The writer is used only to send an interim `100 Continue`. Return an error type that carries the status to send (for example `parseError{status int, msg string}`) and a separate sentinel for a clean close.
- Read each line with `ReadSlice('\n')`, not `ReadString`. `ReadString` grows without limit, while `ReadSlice` returns `bufio.ErrBufferFull` when a line exceeds the buffer, so a client cannot make you allocate unbounded memory. Copy the slice before the next read, because the buffer is reused.
- Require every line to end in `\r\n`; a bare `\n` is a 400.
- Request line: at most 8 KB (414 when exceeded). Split it into exactly three parts on single spaces. The method must be a token of uppercase letters, and `CONNECT` gets 501. The target must start with `/`, else 400. The version must be `HTTP/1.1` or `HTTP/1.0`; another well-formed `HTTP/x.y` gets 505 and anything else 400.
- Headers: read until an empty line, stopping at 100 headers or 16 KB in total (431). Split at the first `:`. The name must be non-empty and use only token characters (RFC 9110: letters, digits, and a few symbols such as `-` and `_`), with no space before the colon. Trim optional whitespace around the value and reject values containing NUL, CR, or LF. A line that starts with a space or tab (obsolete folding) is a 400. Store names lowercased.
- Duplicates: join repeated headers with ` ,  `, except `host` and `content-length`, where a duplicate is a 400. A map overwrites silently, so detect the repeat while parsing.
- HTTP/1.1 requires exactly one `host`, else 400.
- Body framing: if `transfer-encoding` is present, return 400 when `content-length` is also present, otherwise 501 (chunked is out of scope, so every value is unsupported). If `content-length` is present, it must be all ASCII digits (this rejects `+5`, `-5`, and `5, 5`), fit in `int64`, and be at most 1 MB (413). Then read exactly that many bytes with `io.ReadFull`. With neither header the body is empty.
- `Expect`: for `100-continue`, write `HTTP/1.1 100 Continue\r\n\r\n` to `w` before reading the body (skip it when you are about to answer 413). Any other value is a 417.
- Fragmented reads need no manual buffering: the `bufio.Reader` keeps partial data between calls and `ReadFull` waits for the rest of the body. EOF before the first byte of a request is a clean close. EOF in the middle of a request is an aborted request: close without replying.
- Print the parsed struct from `handle` to confirm it.

Verify: GET and POST requests from `curl` print the correct method, path, query, headers, and body, including a larger body sent with `curl --data-binary @file`. Then use a raw TCP client (netcat, or a few lines of Node or Go) to confirm rejections: a request without `Host` gets 400, an `HTTP/2.0` request line gets 505, and `Transfer-Encoding: chunked` gets 501. The full matrix is automated in the Step 8 tests.

Watch for: TCP can split a request anywhere, so never assume one `Read` equals one request; the buffered reader blocks until the bytes arrive, which is what makes this simple in Go. Do not validate `Content-Length` with `strconv.Atoi` alone, because it accepts signs.

## Step 4: Build responses

Goal: send valid HTTP that browsers and `curl` accept.

- Define `Response` with `Status int`, `Headers map[string]string`, and `Body []byte` in `response.go`. For streaming, add `BodyReader io.Reader` and `BodyLen int64` (use one body field or the other, never both). Chunked is out of scope, so a streamed body needs a known length.
- Add a status text map covering 100, 200, 201, 204, 304, 400, 404, 405, 413, 414, 417, 431, 500, 501, and 505.
- Write the response through a `bufio.Writer` on the connection, in this order: `HTTP/1.1 <code> <text>\r\n`, each header as `Key: Value\r\n`, a blank `\r\n`, then the body. Call `Flush` after every response.
- Always set `Content-Length` from the body size (or `BodyLen`) and a `Content-Type`.
- Bodyless cases: for `HEAD`, send the same headers (including the `Content-Length` the matching GET would send) but no body. For `204` and `304`, never send a body, and never send `Content-Length` or `Content-Type` on a `204`.
- Prevent header injection: before writing anything, check that every header name is a token and every value contains no CR, LF, or NUL. If a check fails, return an error and send a 500 instead; never write the bad header. This matters whenever a handler echoes user input into a header.
- Streaming: copy a `BodyReader` with `io.CopyN(w, body, BodyLen)`. If it copies fewer bytes (a file shrank) or fails, close the connection, because the framing is now wrong. Close the reader afterwards if it implements `io.Closer`.
- Write errors: `io.Writer` guarantees a non-nil error on a short write, so no retry loop is needed. Check the error from every write and from `Flush`, stop at the first one, and close the connection.
- Track commit: keep a `committed` flag on the connection writer, set just before the first byte of the status line is written. Once it is set, never write a second response.
- Make `handle` parse a request and answer with a simple `Hello` response.

Verify: a browser shows the text, and `curl -i` shows the correct status line and headers. `curl -I` (HEAD) shows the headers with a `Content-Length` and no body, and it must not hang. The 204 and 304 cases are covered by the Step 8 tests.

Watch for: a wrong `Content-Length` makes clients hang or truncate, a missing blank line before the body breaks the response, and forgetting `Flush` on the `bufio.Writer` leaves the client waiting with no error.

## Step 5: Router

Goal: dispatch each request to a handler by method and path.

- Define `type Handler func(*Request) *Response` and a router holding `map[string]map[string]Handler` (path, then method).
- Add `Handle(method, path string, h Handler)` and `Route(req *Request) *Response` in `router.go`. Match `req.Path` exactly: the parser already stripped the query string, matching is case-sensitive, and there is no trailing-slash magic.
- Return 404 when the path is not registered. Return 405 when it is registered but not for this method, with an `Allow` header listing the registered methods (sorted, with `HEAD` included whenever `GET` is).
- `HEAD` falls back to the `GET` handler; the response writer drops the body.
- Register `GET /`, `GET /hello`, and `POST /echo` (replies with the request body).
- Call the router from `handle` instead of the hardcoded `Hello`. In Step 6, paths with no route go to the static handler before giving up with 404.

Verify: `curl -i` on each route and on `/nope` (404). `curl -i -X DELETE localhost:8080/hello` gives 405 with `Allow: GET, HEAD`. `curl -I localhost:8080/hello` gives 200 with no body. `curl -i "localhost:8080/hello?x=1"` still matches `/hello`.

Watch for: registering routes from several goroutines needs a mutex, but registering them all in `main` before accepting connections avoids the problem.

## Step 6: Static files

Goal: serve files from `public/` when no route matches a GET request.

- In `static.go`, map extensions to MIME types: html, css, js, json, png, jpg, svg, txt, with `application/octet-stream` as the fallback.
- Serve `GET` and `HEAD` only. Any other method on a path with no route gets 405 with `Allow: GET, HEAD`.
- Decode the path with `url.PathUnescape`; invalid percent-encoding is a 400. Reject a decoded path containing a NUL byte or a backslash (400). Treat `/` as `/index.html`.
- Resolve the root once at startup: `filepath.Abs("public")`, then `filepath.EvalSymlinks` on the result.
- For each request build `full := filepath.Join(root, filepath.Clean("/" + decoded))`, then call `filepath.EvalSymlinks(full)` (an error means 404). This resolves symlinks, so a link inside `public/` that points outside it fails the next check.
- Check containment with `rel, err := filepath.Rel(root, resolved)`: answer 404 when `err != nil`, `rel == ".."`, or `rel` starts with `".." + string(filepath.Separator)`. Do not use a bare `strings.HasPrefix(rel, "..")`, which wrongly rejects a file named `..notes.txt`.
- Open the resolved path (not the original) with `os.Open`, get the size from `Stat`, and return 404 for directories and missing files.
- Return the file as a `Response` with `BodyReader` and `BodyLen`, so it streams with `io.CopyN` and is never loaded into memory. The response writer closes the file.

Verify: a small HTML page with CSS and an image loads fully in the browser. `curl --path-as-is http://localhost:8080/../main.go`, `/%2e%2e/main.go`, and `/..%2fmain.go` are all rejected, while `/%zz` and `/a%00b` return 400. Create a symlink that escapes the root with ln -s: link `public/escape` to a folder outside `public/` and confirm it returns 404.

Watch for: path traversal is the classic bug here, so test encoded and symlink variants, not just `../`. A small check-then-open race remains between `EvalSymlinks` and `Open`; opening the resolved path keeps that window small, which is acceptable at this scope. The file must be closed even when the write fails.

## Step 7: Keep-alive

Goal: handle many requests on one connection, as HTTP/1.1 does by default.

- Create one `bufio.Reader` and one `bufio.Writer` per connection and reuse them for every request. Never create new ones per request, or bytes already buffered from a pipelined request are lost.
- Wrap parse, route, and write in a loop inside `handle`, and call `Flush` after each response.
- Before each request, call `conn.SetReadDeadline(time.Now().Add(5 * time.Second))` and `reader.Peek(1)` to wait for the first byte. A timeout or `io.EOF` here is a normal idle close with no response. Once a byte arrives, set a new read deadline (for example 10 seconds) for the whole request. Before each response write, call `conn.SetWriteDeadline` (for example 10 seconds).
- Decide persistence per request. Split the `Connection` header on commas, trim spaces, and compare each token case-insensitively. HTTP/1.1 stays open unless a `close` token is present. HTTP/1.0 closes unless a `keep-alive` token is present. If both appear, close wins.
- Send `Connection: close` whenever you will close, and `Connection: keep-alive` when answering an HTTP/1.0 client that asked for it.
- Close the connection after any response sent before the request body was fully read (413, 417, and parse errors), because the leftover bytes cannot be trusted as the next request.

Verify: `curl -v http://localhost:8080/a http://localhost:8080/b` reuses one connection (look for "Re-using existing connection"). An idle `telnet` session is closed after about 5 seconds. Two requests sent in a single write (pipelined) are both answered, in order. `curl --http1.0 -v` closes after one response.

Watch for: in this design `parseRequest` reads the whole body, so a handler can never leave one unread. The danger is an early rejection (413, 417, 400) that stops before the body, so close the connection in those cases. Treat a timeout between requests as a normal close, not an error.

## Step 8: Hardening and tests

Goal: survive bad input and load without crashing, and prove it with tests.

- Return 400 for a malformed request line or header, 414 for a request line over 8 KB, and 431 for more than 100 headers or over 16 KB of headers. Send 413 when `Content-Length` exceeds 1 MB, before reading the body. Return 417 for an `Expect` value other than `100-continue`, 501 for `Transfer-Encoding` and `CONNECT`, and 505 for an unsupported HTTP version. Keep every limit as a named constant in one place.
- Wrap each request in a function with `defer recover()` that covers both the handler and the response write. If a handler panics and nothing is committed yet, send a 500. If `committed` is already set, do not write again: log it and close the connection.
- Treat disconnected clients as normal. `io.EOF`, connection reset, broken pipe, `net.ErrClosed`, and timeouts (check with `errors.Is` and `errors.As` to `net.Error`) end that connection quietly, with no 500 and no stack trace.
- Bound every read of headers and body by the limits above, so a client cannot make you allocate unbounded memory or hold a goroutine forever (the deadlines from Step 7 cover the second case).
- Load test with `npx autocannon -c 100 -d 10 http://localhost:8080/hello` while running with `-race`.

Tests: put each in a `_test.go` file next to the code and run `go test -race ./...`.

- **Parser** (`request_test.go`): use `net.Pipe()` and write the request from a goroutine one byte at a time, then in random-sized pieces, to prove fragmented reads work. Close both pipe ends with `defer` so a failing test cannot leave the writer blocked. Test two requests back to back on one reader. Add a table of bad inputs: missing `Host`, bare LF, space before the colon, invalid header name, folded header, duplicate `Content-Length`, non-numeric and negative `Content-Length`, `Content-Length` plus `Transfer-Encoding`, `Transfer-Encoding: chunked` (501), `HTTP/2.0` (505), oversized request line (414), 101 headers (431), oversized header block (431), body over 1 MB (413), `Expect: foo` (417). Also check that duplicate ordinary headers are joined with ` ,  `.
- **Response writer** (`response_test.go`): write into a `bytes.Buffer`. Check `HEAD` (headers, no body), `204` and `304` (no body, and no `Content-Length` on `204`), header injection rejected (a value containing CRLF), the `committed` flag, and a small `errWriter` that fails after N bytes to confirm errors propagate and the connection is marked for closing.
- **Router** (`router_test.go`): 404, 405 with a sorted `Allow`, `HEAD` falling back to `GET`, and a path with a query string.
- **Static** (`static_test.go`): build the root with `t.TempDir()`. Test traversal (`../`, `%2e%2e`, `%2f`, backslash, NUL), invalid percent-encoding, a directory, a missing file, and a symlink pointing outside the root (call `t.Skip` if `os.Symlink` fails). Assert that files are returned through `BodyReader`, not `Body`.
- **Server** (`server_test.go`): start the server on `127.0.0.1:0`, connect with `net.Dial`, and send several requests over one connection using a small `readResponse` helper that reads the status line, headers, and exactly `Content-Length` bytes (no `net/http` client). Cover `Connection: close`, HTTP/1.0, pipelined requests, the idle timeout (use a short timeout constant), and a client that disconnects mid-request.
- **Concurrency**: from the server test, run 50 goroutines that each open a connection and make 20 requests, under `-race`.

Verify: send garbage with a raw TCP client, a 10 MB POST, and a huge header, and confirm clean 4xx responses with the connection closed. `go test -race ./...` passes, the load test finishes with zero errors and no race warnings, memory stays flat, and `grep -rn '"net/http' --include='*.go' .` prints nothing.

Watch for: a goroutine blocked forever on a dead client (fixed by the read deadline), unbounded buffers (fixed by the size caps), and `net.Pipe` tests that hang because it is unbuffered, so every write needs a reader running in another goroutine.

## Stretch goals, in order

1. Chunked transfer encoding, both parsing and sending.
2. Request logging and graceful shutdown on Ctrl+C.
3. TLS: wrap the listener with `crypto/tls` so the parser stays unchanged.
4. HTTP/2, only as a separate follow-up project.

## Done when

- [ ] A small static site loads in a real browser from `public/`.
- [ ] `curl` can GET, HEAD, and POST against your routes.
- [ ] Two requests reuse one connection, and pipelined requests are answered in order.
- [ ] Malformed, oversized, smuggling-style (`Content-Length` plus `Transfer-Encoding`, duplicate `Content-Length`), and traversal requests get the right 4xx or 5xx and a closed connection, with no crash.
- [ ] Unit tests for the parser, response writer, router, and static handler pass with `go test -race ./...`.
- [ ] The `autocannon` run is clean under `-race`.
- [ ] A `grep` for `net/http` finds nothing, and only standard-library packages are used.
- [ ] A README documents the architecture, example requests, the protocol scope table, and the load test results, and is pushed to GitHub.
