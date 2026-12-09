# Content Security Policy per response

Each app sends one strict Content-Security-Policy on every response. A few
pages need one more source: a Tidings story with a podcast episode plays
audio from the publisher, so that page needs `media-src` for the publisher's
host. `csp` adds that source to a copy of the base policy for that response
only, and refuses anything that would weaken the policy or break the header.

```go
var basePolicy = csp.MustParse("default-src 'none'; style-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self'; form-action 'self'; base-uri 'none'; frame-ancestors 'none'")

func (a *App) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	basePolicy.Set(w.Header())
	// ...
}

func storyPolicy(audio string) csp.Policy {
	origin, err := csp.Origin(audio) // "http://audio.example.com"
	if err != nil {
		return basePolicy
	}
	policy, err := basePolicy.With("media-src", origin, "https:")
	if err != nil {
		return basePolicy
	}
	return policy
}
```

A handler that needs the extra source calls `storyPolicy(e.AudioURL).Set(w.Header())`
before writing; the later `Set` replaces the base header.

## What `With` does

`With(directive, sources...)` returns a new policy; the base is never
modified, so one parsed base can be shared by every request.

- **It only widens.** When the directive is missing, it starts from what
  the browser would have used in its place, the nearest fallback (CSP Level
  3: `script-src-elem` falls back to `script-src`, then `default-src`;
  `worker-src` to `child-src`, `script-src`, `default-src`; and so on). So
  adding `media-src https://cdn.example.com` to a policy with
  `default-src 'self'` gives `media-src 'self' https://cdn.example.com`, not
  a policy that suddenly refuses `'self'`.
- `'none'` is dropped when a source is added, since it cannot be combined.
- Repeated sources are not added twice.
- A directive that nothing restricts yet (no fallback set, or a missing
  `form-action`, `base-uri` or `frame-ancestors`) returns `ErrDirective`:
  adding a source there would narrow it, which is a different decision.
- Only fetch directives and `base-uri`, `form-action` and
  `frame-ancestors` can be extended. `sandbox`, `report-uri`,
  `upgrade-insecure-requests` and unknown names return `ErrDirective`.

## Allowed sources

| Source | Where |
| --- | --- |
| `'self'` | any |
| `https:`, `wss:`, `http:`, `ws:` | any (plain transport only when named on purpose) |
| `data:`, `blob:` | `img-src`, `media-src`, `font-src` |
| `scheme://host[:port]` with http, https, ws or wss, a lowercase ASCII host or IP literal, no path or wildcard | any |
| `'nonce-...'`, `'sha256-...'`, `'sha384-...'`, `'sha512-...'` with base64 content | `script-src*`, `style-src*` |

Everything else returns `ErrSource`, including `'unsafe-inline'`,
`'unsafe-eval'`, `'unsafe-hashes'`, `'wasm-unsafe-eval'`, `'strict-dynamic'`,
`*` and wildcard hosts, uppercase hosts, and any text with spaces,
semicolons, commas, quotes or control characters that could end the
directive and start another. Build host sources with `csp.Origin(url)`,
which lowercases and refuses credentials and hosts `With` would refuse.

`Parse` checks the base policy itself: a repeated directive (which browsers
silently ignore), a malformed name, or a value with a comma, control
character or non-ASCII byte returns `ErrPolicy`. `MustParse` panics, for a
constant.

## Adoption

Tidings should adopt it: `basePolicy` in `internal/reader/app.go` becomes a
`csp.Policy`, and `storyPolicy` in `internal/reader/podcasts.go` shrinks to
the `Origin` and `With` calls above. That also closes a gap: `storyPolicy`
concatenates `u.Host` into the header unchecked, and `url.Parse` accepts
hosts such as `x;frame-src` for an `http:` episode address. A feed could then
end `media-src` early and add a directive the base policy does not set.
`Origin` refuses such hosts.

Folkweave, Imvault, Songstead and Witmoot send a fixed policy today and need
nothing yet. Parsing their constants with `csp.MustParse` at startup is a
cheap guard against a repeated directive, and the first page that needs an
extra source (a Songstead embed host, for example) should use `With`.
