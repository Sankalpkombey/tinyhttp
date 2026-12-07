# tinyHTTP

A small HTTP/1.1 server written in Go from raw TCP sockets: no `net/http`, no frameworks, and no
third-party packages.

I built tinyHTTP with two goals: to understand how HTTP works beneath the abstractions we use
every day, and to learn Go by building something real.

Writing a server from scratch forced me to answer questions I had never thought about. Where does
one request end and the next begin? What should happen when a client disconnects halfway through?
How do you stop someone from reading files outside the folder you meant to share?

It also turned out to be a great way to learn Go. Concurrency, buffered I/O, interfaces, error
handling and testing all showed up as solutions to real problems, which made them much easier to
understand than isolated exercises would have.

---

## Quick start

You need Go 1.27 or newer (see `go.mod`).

```sh
go run .
```

The server listens on port **8080** and serves files from `public/`. Open
<http://localhost:8080> in a browser, or try it with curl:

```sh
$ curl -i localhost:8080/hello
HTTP/1.1 200 OK
Content-Type: text/plain; charset=utf-8
Content-Length: 14

Hello, World!
```

```sh
$ curl -i -X POST -d 'ping' localhost:8080/echo
HTTP/1.1 200 OK
Content-Type: text/plain; charset=utf-8
Content-Length: 4

ping
```

```sh
$ curl -I localhost:8080/style.css        # HEAD: headers only, no body
HTTP/1.1 200 OK
Content-Type: text/css; charset=utf-8
Content-Length: 82
```

```sh
$ curl -i -X DELETE localhost:8080/hello
HTTP/1.1 405 Method Not Allowed
Allow: GET, HEAD
Content-Type: text/plain; charset=utf-8
Content-Length: 19

Method Not Allowed
```

(Header order can vary between runs. They're stored in a map.)

---

## How a request flows through the server

```
 client ──TCP──▶ listener.Accept()                          server.go
                      │
                      ▼  one goroutine per connection
                 handleConn ── loop, once per request ──────────────┐
                      │                                             │
          wait up to 5s for the first byte (Peek)                   │
              nothing arrives? ──▶ close quietly                    │
                      │                                             │
          parseRequest: request line, headers, body  request.go     │
              bad input? ──▶ 4xx/5xx + Connection: close            │
                      │                                             │
          router.Route                                router.go     │
              known path ──▶ handler (or 405 / HEAD→GET)            │
              unknown path ──▶ static file from public/  static.go  │
                      │                                             │
          responseWriter.write                        response.go   │
                      │                                             │
          client asked to close? ── yes ──▶ close                   │
                      └── no ─────────────────────────────────────▶─┘
```

The important idea: **TCP has no idea what an HTTP request is.** It's one long stream of bytes. A
single read might contain half a request, or three requests at once. The server finds the
boundaries itself: headers end at the first empty line, and the body is exactly
`Content-Length` bytes. Get that wrong by a single byte, and every request after it on the same
connection is garbage.

### What each file does

| File | Responsibility |
|---|---|
| `main.go` | Wires things together: registers routes, sets up static files, starts listening. |
| `server.go` | The accept loop and the per-connection loop: deadlines, keep-alive decisions, panic recovery. |
| `request.go` | Turns raw bytes into a `Request`. All the protocol validation and size limits live here. |
| `response.go` | Turns a `Response` into bytes on the wire: status line, headers, body. |
| `router.go` | Matches method + path to a handler. Answers 404 and 405 (with an `Allow` header). |
| `static.go` | Serves files from `public/` safely, streaming them instead of loading them into memory. |
| `handlers.go` | The example routes: `GET /hello` and `POST /echo`. |

---

## What it supports (and what it refuses)

Anything not listed as supported is rejected with a clear status code. It's never silently
misread. Whenever the server rejects a request before reading all of it, it closes the
connection, because the leftover bytes can't be trusted as the next request.

| Area | Behaviour |
|---|---|
| HTTP versions | `HTTP/1.1` and `HTTP/1.0`. Any other well-formed version gets **505**; a malformed one gets **400**. |
| Methods | `GET`, `HEAD`, `POST` are routed. Other methods get **405** on a known path, **404** otherwise. `CONNECT` gets **501**. |
| Request target | Only the `/path?query` form. Anything else gets **400**. |
| `Host` header | Required (exactly once) for HTTP/1.1, otherwise **400**. Optional for HTTP/1.0. |
| Header syntax | `CRLF` line endings, valid header names, no space before the colon, no folded lines. Violations get **400**. |
| `Content-Length` | Digits only, one header only. Bad or duplicate values get **400**; over 1 MB gets **413**. |
| `Transfer-Encoding` | Not supported at all (including `chunked`): **501**. Combined with `Content-Length`: **400**. |
| `Expect` | `100-continue` gets an interim `100 Continue`. Anything else gets **417**. |
| Keep-alive | HTTP/1.1 connections stay open by default; HTTP/1.0 ones close unless they ask for `keep-alive`. Pipelined requests are answered in order. |
| `Upgrade` / WebSockets | Ignored. The request is handled as plain HTTP. |
| TLS, HTTP/2 | Not supported. Both end in a **400** and a closed connection. |

### Limits

All limits are named constants, so they're easy to find and change.

| Limit | Value | Where |
|---|---|---|
| Request line | 8 KB → **414** | `readBufferSize` in `request.go` |
| Header count | 100 → **431** | `maxHeaderCount` |
| Total header size | 16 KB → **431** | `maxHeaderBytes` |
| Request body | 1 MB → **413** | `maxBodyBytes` |
| Idle time between requests | 5 s | `idleTimeout` in `server.go` |
| Time to read one request | 10 s | `readTimeout` |
| Time to write one response | 10 s | `writeTimeout` |

---

## Security: what I paid attention to

- **Request smuggling.** A request with both `Content-Length` and `Transfer-Encoding`, or with two
  `Content-Length` headers, is rejected. These are the classic ways to make a server and a proxy
  disagree about where a request ends.
- **Memory limits.** Lines are read with `bufio.Reader.ReadSlice`, which refuses to grow past its
  buffer. No client can make the server allocate unbounded memory with an endless header or a
  huge `Content-Length`.
- **Slow or silent clients.** Every connection has read and write deadlines, so a client that goes
  quiet can't hold a goroutine forever.
- **Header injection.** Before anything is sent, every response header is checked for `\r`, `\n`
  and `NUL`. A bad header turns into a clean 500 instead of a forged response.
- **Path traversal.** Static paths are percent-decoded, cleaned, have their symlinks resolved, and
  then must still be inside `public/`. That's two independent layers: in testing, removing either
  one alone still blocked every `..` attack, and only removing both leaked a file. Encoded tricks
  like `%2e%2e` and `..%2f` and symlinks pointing outside `public/` all get **404**.
- **Panics.** A panicking handler is recovered per request. The client gets a 500 (if nothing was
  sent yet) and the rest of the server keeps running.

---

## Tests

```sh
go test -race ./...
```

There are 123 tests and subtests, all run with the race detector. They use only the standard
library (no `net/http/httptest`).

| File | What it proves |
|---|---|
| `request_test.go` | Every malformed or oversized input gets the right status code; limits are exact (100 headers OK, 101 rejected); requests split across many tiny TCP reads still parse correctly (using `net.Pipe`). |
| `response_test.go` | Correct framing; `HEAD`, 204 and 304 send no body; injected headers are rejected **before** a single byte is written; streamed files are always closed; write errors are reported. |
| `router_test.go` | 404, 405 with a sorted `Allow` header, `HEAD` falling back to `GET`, exact path matching. |
| `static_test.go` | Builds a fake site with a real "secret" file just outside it, then attacks it with `..`, encoded `..`, and escaping symlinks. |
| `server_test.go` | Runs the real server on a random port: keep-alive, `Connection: close`, HTTP/1.0, pipelining, idle timeout, panic recovery, and 50 clients × 20 requests at the same time. |

A trick I used throughout: **break the code on purpose and check that a test goes red.** For
example, creating the connection's `bufio.Reader` inside the keep-alive loop passes every unit test
but makes the pipelining test fail. That bug only shows up when the whole server runs.

---

## Performance

Measured with [autocannon](https://github.com/mcollina/autocannon), 100 concurrent connections for
10 seconds, on an AMD Ryzen 5 5500U (6 cores / 12 threads), Go 1.27, with client and server on the
same machine.

| Scenario | Requests/sec | p99 latency |
|---|---|---|
| `GET /hello`, autocannon with 4 worker threads | **~134,000** | 2 ms |
| `GET /hello`, autocannon with 1 worker thread | ~55,000 | 2 ms |
| `GET /style.css` (static file), 1 worker | ~52,000 | 3 ms |

Things I learned from measuring:

- **Check that you're measuring the server, not the tool.** My first runs showed almost the same
  speed with and without Go's race detector, which normally slows things down 5–10×. The real
  bottleneck was autocannon itself, running on one CPU core. Giving it 4 workers more than doubled
  the number. Since client and server share one machine, even 134k is a lower bound.
- **Logging every request cost about 2%** when the log goes to a file.
- **It stays healthy under load.** Over about 2.7 million requests with `-race` enabled there were
  zero errors, zero data races and zero panics. Memory levelled off at about 90 MB, and after
  374,000 static-file responses only 6 file descriptors were open, so no file handles leaked.

### Abuse tests

I also sent it things a broken or hostile client would send. In every case it answered correctly
and kept serving other clients.

| What I sent | What came back |
|---|---|
| Random garbage | 400, connection closed |
| A 10 MB upload | 413 |
| A 20 KB header / 101 headers | 431 |
| `Content-Length` + `Transfer-Encoding` | 400, connection closed |
| A TLS handshake on the plain port | 400, connection closed |
| An HTTP/2 connection preface | 400, connection closed |
| `/../main.go` and encoded variants | 404, never the source code |
| Half a request, then silence | closed after the 10 s read timeout |

---

## Known limitations

This is a learning project, and these are deliberate choices or honest gaps:

- **No chunked transfer encoding**, in either direction. Request bodies need a `Content-Length`,
  and responses always send one, so a response can't stream data of unknown length.
- **No TLS and no HTTP/2.**
- **No directory listings or nested index pages.** Only `/` maps to `index.html`; `/docs/` won't
  look for `docs/index.html`.
- **A small race in static serving.** Between checking a path and opening the file, the filesystem
  could change (a "check-then-open" race). Opening the already-resolved path keeps that window
  tiny, which is fine at this scale but not something a production server would accept.
- **No graceful shutdown.** Ctrl+C stops the server immediately, even mid-response.
- **Exact-match routing only.** No `/users/:id` style patterns, no trailing-slash redirects.
