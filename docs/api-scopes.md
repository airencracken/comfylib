# API key scopes

`apiscope` gives every Comfyware app the same model for what an API key may
do. An app declares its scopes once, each key holds a subset, and every API
route names the one scope it needs. A route that names no scope cannot be
registered, so a new route cannot quietly accept every key.

It is a separate package from `token` on purpose: `token` mints and compares
secrets and has no HTTP dependency, while scopes are an authorization policy
with routing and RFC 6750 responses. Apps that only need tokens keep importing
`token` alone.

## Declaring scopes

```go
var Scopes = apiscope.MustDeclare(
	apiscope.Scope{Name: "read", Label: "Read", Description: "See your photos, albums and thumbnails."},
	apiscope.Scope{Name: "upload", Label: "Upload", Description: "Add new photos. Cannot change or delete anything."},
	apiscope.Scope{Name: "write", Label: "Change", Description: "Edit, tag, move and delete photos and albums."},
)
```

Names are short and lowercase: a letter, then letters, digits, `-` or `_`, up
to 32 bytes. An app may declare up to 64. Every scope needs a label and a
description, so keys pages across the suite explain the same thing in the same
words. `Set.Scopes()` returns them in declaration order for a form.

## Storing a key's scopes

Store `grant.String()`: the held names, sorted and separated by single
spaces, such as `read upload`. Read it back with `Set.Parse`, which:

- refuses any name the app did not declare, including different case
  (`Read`) and look-alike characters;
- refuses empty elements and stray whitespace (`read  write`, ` read`);
- refuses an empty list (`ErrNoScopes`), since a stored key with no scopes is
  almost certainly a bug;
- collapses duplicates, so `write read read` reads as `read write`.

`Parse(g.String())` always returns a grant equal to `g`, and formatting a
parsed grant again changes nothing. Use `Set.Grant(names...)` for names from a
form, such as checkbox values; it applies the same rules.

When adding scopes to an app that already issued keys, migrate existing keys
to `Set.All().String()` so nothing that worked stops working.

`Grant.Has`, `Grant.Covers` (subset), `Grant.Without` and `Grant.Equal`
answer questions about a grant. The zero `Grant` means no key was presented;
`Set.None()` is a valid key holding no scopes.

## Reading the token

`Bearer` reads `Authorization: Bearer <token>`. The scheme is matched without
regard to case, the token must be one token68 value of at most 512 bytes, and
repeated Authorization headers are refused. An Authorization header with
another scheme, such as Basic credentials added by a reverse proxy, is
ignored rather than refused.

| App | Configuration |
| --- | --- |
| Imvault | `Bearer{Header: "X-API-Key", Shape: apiscope.Prefixed("imv")}` |
| Tidings reading tokens | `Bearer{Shape: tdsShape}`, where the shape checks `tds_` and 64 hex digits |
| Overlook terminal tokens | `Bearer{Shape: tokenShape}`, where the shape checks 64 lowercase hex digits |

With `Header` set, the bare token may arrive in that header instead. A request
that sends a bearer token in both places is refused as ambiguous.

`Token` returns `ErrNoToken` when nothing was sent and `ErrMalformedToken`
when something was sent that cannot be a key the app issued. Look up only a
token that passed.

## Routing

Authenticate the key in the app's middleware, then record its grant:

```go
grant, err := Scopes.Parse(key.Scopes)
if err != nil {
	// A stored list the app cannot read: treat the key as invalid.
}
ctx := apiscope.WithGrant(r.Context(), grant)
```

Register every API route on a `Router` and mount it at its prefix:

```go
api := &apiscope.Router{
	Set:    Scopes,
	Prefix: "/api/v1/",
	Realm:  "imvault",
	Bearer: apiscope.Bearer{Header: "X-API-Key", Shape: apiscope.Prefixed("imv")},
	Refuse: writeJSONRefusal, // optional; plain text otherwise
}
api.HandleFunc("GET /api/v1/files/{id}", "read", s.apiFile)
api.HandleFunc("POST /api/v1/upload", "upload", s.apiUpload)
api.HandleFunc("DELETE /api/v1/files/{id}", "write", s.apiDeleteFile)
mux.Handle("/api/v1/", api)
```

The scope is never inferred from the HTTP method. A `GET` route that records
something is still free to require `write`. A `GET` route also answers `HEAD`
under the same scope, as `http.ServeMux` does.

Requests for a path or method the router does not know get 404 or 405 and
reach no handler. For key-authenticated paths outside the API, such as media
downloads, wrap the handler with `api.Require("read", handler)`.

## Refusals

Refusals follow RFC 6750 and carry `Cache-Control: no-store`:

| Situation | Status | Challenge |
| --- | --- | --- |
| No key | 401 | `Bearer realm="imvault"` |
| A key was sent but not accepted | 401 | `Bearer realm="imvault", error="invalid_token"` |
| A valid key lacks the route's scope | 403 | `Bearer realm="imvault", error="insufficient_scope", scope="write"` |

The body explains the refusal in plain language and names the permission by
its label. It never echoes the presented key. Set `Router.Refuse` to write the
same message in the app's JSON error shape; the router has already set the
headers.

## Proving every route is scoped

`apiscopetest` checks this from the app's route-table tests:

```go
func TestEveryAPIRouteDeclaresAScope(t *testing.T) {
	srv := newTestServer(t)
	apiscopetest.Declared(t, srv.API(), registeredPatterns(t))
	apiscopetest.Coverage(t, srv.API(), func(t testing.TB, method, path string, g apiscope.Grant) *http.Response {
		return srv.requestWithKey(t, method, path, g) // a real key holding g.String(), or none for the zero Grant
	})
}
```

`Declared` fails for any pattern under the router's prefix that the app
registered somewhere other than the router. `Coverage` sends every route,
through the app's real middleware, a request with no key, a key with no
scopes, a key with every scope but the route's own, and a key with only the
route's scope. The first must get 401, the next two must get 403 naming the
route's scope, and the last must get past the scope check. An app whose store
cannot hold a key with no scopes returns nil from the probe for that grant,
and that one probe is skipped. Wildcards are
filled with `apiscopetest.ProbeValue`, so the last request finds nothing to
change.
