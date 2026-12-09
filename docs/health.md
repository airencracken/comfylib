# Health checks

`health` gives every app the same `/healthz` answer and gives Overlook (and
anything else that watches the suite) one hardened client to read it.

## Serving `/healthz`

```go
healthz, err := health.Handler(version.Release, func(ctx context.Context) error {
	return store.DB().PingContext(ctx)
})
if err != nil {
	return err // the release version is malformed
}
mux.Handle("GET "+health.Path, healthz)
```

The handler answers `GET` and `HEAD`:

- `200 ok` when `ready` returns nil, or when `ready` is nil;
- `503 unavailable` when `ready` fails. The error is never shown: a health
  endpoint is public, and a database path or driver message does not belong
  on it. Log in `ready` if you want the reason;
- `405` with `Allow: GET, HEAD` for every other method.

Every answer is `text/plain; charset=utf-8`, `no-store` and `nosniff`. Keep
`ready` cheap, such as a ping; the endpoint is polled every minute.

### The version header

Pass the release version to send it as `Comfyware-Version`, which Overlook
shows beside each app. It must be 1 to 32 characters: letters, digits, `.`,
`+` and `-`, starting with a letter or digit (`0.14.0`, `v1.2.3`,
`1.0.0-rc.1+build.5`). `Handler` returns `ErrVersion` for anything else, so a
malformed build setting fails at startup instead of sending a header that
watchers would ignore. Pass `""` in development builds to send no header.
`health.ValidVersion` is the same check, and the client applies it to what it
reads.

The endpoint stays reachable during first-owner setup: `setup.Handler.Wrap`
already passes `/healthz` through.

## Checking another app

```go
client := health.NewClient(health.ClientOptions{Timeout: 3 * time.Second, UserAgent: "Overlook health check"})
result, err := client.Check(ctx, "https://photos.example.com")
```

`Check` requests `/healthz` at the origin's scheme, host and port; any path
in the configured address is ignored. It returns a `Result` with the version
and elapsed time only for HTTP 200 with the body `ok` (surrounding whitespace
allowed). The policy is fixed, so every watcher behaves the same:

| Rule | Value |
| --- | --- |
| Proxy | never, whatever `HTTP_PROXY` says |
| Timeout | `Timeout` for the whole check, default 5 seconds, also applied to connecting, TLS and waiting for headers |
| Redirects | at most 3, each to the same scheme, host and port |
| Response headers | at most 16 KiB |
| Body | at most 64 bytes |
| Cookies | none kept |
| TLS | 1.2 or later, system roots unless `RootCAs` is set |

Failures are errors you can test with `errors.Is` and `errors.As`:
`ErrOrigin`, `ErrOffOrigin`, `ErrTooManyRedirects`, `ErrBodyTooLarge`,
`ErrUnexpectedBody`, `*StatusError`, or a transport error such as a timeout
or a certificate failure. Errors never contain response data, so a watcher
can turn them into its own plain sentences.

The client does not refuse private addresses: health checks usually target
the operator's own network. Only pass it origins from the operator's
configuration, never one from a request. For addresses members supply, see
[public web addresses](public-web.md).

## Adoption

| App | Change | Deletes |
| --- | --- | --- |
| Folkweave | `health.Handler(version, nil)` | the inline `GET /healthz` func in `internal/folkweave/web.go` |
| Imvault | `health.Handler(version, store.DB().PingContext)` | `Server.handleHealth` in `internal/web/server.go` |
| Songstead | `health.Handler(version, ...)` | its own `/healthz` handler |
| Tidings | `health.Handler(version, a.Store.DB.PingContext)` | the `/healthz` branch and its method check in `App.ServeHTTP` (`internal/reader/app.go`) |
| Witmoot | `health.Handler(version, nil)` | the inline `GET /healthz` func in `internal/forum/web.go` |
| Overlook | `health.NewClient` in `newHealthChecker`, keeping its cache, logging and reason sentences | the `http.Transport` and `CheckRedirect` setup, the body, status and version checks in `check`, `healthBodyLimit`, `healthRedirectLimit`, `healthVersion` and the two redirect errors in `internal/dashboard/app_health.go` |

Two differences an adopting app should know about:

- Overlook's README promises up to three redirects, but its `CheckRedirect`
  refuses the third (`len(via) >= 3`). The shared client follows three.
- `comfy-doctor --probe` (`diagnostics.probeHealth`) deliberately follows no
  redirects at all, and a mutation test guards that. It is left as it is;
  switching it to this client would be a behaviour change for operators.
