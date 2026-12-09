# Public web addresses

`publicweb` is for addresses a server fetches on a member's behalf: a feed,
a podcast episode, a link preview. Such a fetch runs inside the operator's
network, so an address like `http://192.168.1.1/admin` or
`http://169.254.169.254/` would let a member reach services nobody meant to
expose. The package refuses those at two points: when the address is
entered, and again when the connection is made.

Do not use it for addresses the operator configures, such as Folkweave's
Imvault origin or Overlook's app list. Those are private on purpose; see
[health checks](health.md) for that case.

## Checking an address

```go
address, err := publicweb.String(r.PostFormValue("feed"))
if err != nil {
	// err reads as a sentence for the member, such as
	// "only web ports 80 and 443 are supported".
}
```

`Parse` returns a `*url.URL` and `String` the normalized text: surrounding
spaces trimmed, scheme and host lowercased, the fragment dropped, and an
empty path written as `/`. Both refuse:

| Rule | Error |
| --- | --- |
| over 2048 bytes | `ErrTooLong` |
| invalid UTF-8; control characters, whitespace, backslashes, NBSP, U+2028/2029 or BOM inside the address; other schemes; relative or opaque forms | `ErrInvalid` |
| a username or password | `ErrCredentials` |
| a port other than 80 or 443, or an empty port after `:` | `ErrPort` |
| `localhost` and `*.localhost`; names ending in `.local`, `.internal`, `.localdomain`, `.home.arpa`, `.test`, `.example`, `.invalid` or `.onion`; names with no dot; non-ASCII names (use punycode); labels that are not letters, digits, `-` or `_`; a numeric final label such as `127.1`, `2130706433` or `0x7f.0.0.1`, which some resolvers read as IPv4 | `ErrHost` |
| an IP literal that is not public, or one with a zone | `ErrPrivate` |

`PublicAddr` decides what is public: not loopback, private, link-local,
multicast, unspecified, carrier-grade NAT (100.64.0.0/10), documentation,
benchmarking, reserved, 6to4, Teredo or NAT64, and for IPv6 only the global
unicast block 2000::/3. IPv4-mapped IPv6 is judged as IPv4.
`CheckHost` applies the host rules alone.

## Fetching safely

A public name can still resolve to a private address, and a name can answer
differently the second time it is looked up (DNS rebinding). Fetch through
`Dialer`, which resolves the name itself, refuses the connection if any
answer is not public, and then dials the checked IP directly, so no second
lookup happens:

```go
dialer := &publicweb.Dialer{Timeout: 10 * time.Second}
client := &http.Client{
	Transport: &http.Transport{
		DialContext:            dialer.DialContext,
		Proxy:                  nil,
		ResponseHeaderTimeout:  15 * time.Second,
		MaxResponseHeaderBytes: 64 << 10,
	},
	CheckRedirect: publicweb.CheckRedirect(5),
	Timeout:       25 * time.Second,
}
```

- The dialer also refuses ports other than 80 and 443 and non-TCP networks,
  so a redirect the client follows cannot reach anything `Parse` would
  refuse.
- A name with one private answer among public ones is refused outright, not
  filtered: that is either a misconfiguration or an attack.
- `CheckRedirect(n)` follows at most `n` redirects, each to an address
  `Parse` accepts.
- Never give the transport a proxy: the proxy would make the connection, and
  the checks would apply to the proxy's address instead.
- `Resolver` may be replaced (for tests, or a dedicated resolver); it
  defaults to `net.DefaultResolver`.

## Adoption

Tidings should adopt it for feeds, podcast episodes and anything else it
fetches. It would delete `WebURL` in `internal/reader/feed.go`, `publicIP`
and the `DialContext` and `CheckRedirect` closures in `NewFetcher`
(`internal/reader/fetch.go`), keeping its own TLS curve settings, timeouts and
user agent. `String` keeps Tidings' normalization, so stored feed addresses
do not change. The difference is that Tidings now refuses `localhost`,
`.local`, dotless names and private IP literals when a feed is added, instead
of only failing at fetch time, so the member sees why at once.

Any app that adds link previews or remote fetches should use it from the
start. `reference.URL` stays as it is: it validates links that are shown, not
fetched, and allows any port.
