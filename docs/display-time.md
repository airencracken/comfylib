# Account display timezones

`displaytime` validates IANA timezone names, stores each account's choice and
formats times in it. Timezone data is embedded. The default is UTC.

## Storing the choice

- Witmoot keeps its own account column. Other apps call `Initialize` at
  writable startup, `Read` in their account middleware and `ForgetMember` in
  their account-deletion transaction. `Initialize` rejects a newer schema.
- `ParseForm` rejects repeated fields. `Save` runs your SQL statement with the
  validated name and account ID. Keep your active-account condition in that
  statement; a missing or inactive account returns an error.

## Formatting

- `Formatter` shows instants in the reader's timezone, including daylight
  saving. `ISO` always returns UTC. Keep storage, APIs, exports and analytics
  days in UTC.
- Camera metadata without an offset is not an instant; don't convert it.
- Build templates once with `NewTemplates` and pass the reader's timezone to
  `ExecuteTemplate`. It caches at most 32 timezone variants. Guests and
  invalid saved values get UTC.

## Reading a date and time from a form

A `<input type="datetime-local">` submits a wall-clock time with no zone,
such as `2026-12-24T18:00`. The member means their own timezone, so read it
there:

```go
starts, err := displaytime.ParseFuture(r.PostFormValue("starts"), formatter.Location(), time.Now(), 2*366*24*time.Hour)
```

`ParseLocal` reads the value as an instant in the given location (nil means
UTC). `ParseFuture` also requires the time to be after now
(`ErrNotFuture`) and no later than now plus the horizon (`ErrBeyondHorizon`).
Malformed values return `ErrLocalTime`. All three errors read as plain
sentences a form can show.

Only the two shapes a browser sends are accepted: `YYYY-MM-DDTHH:MM`, and
`YYYY-MM-DDTHH:MM:SS` when the input's `step` is under a minute. Every field
must be zero-padded. Fractional seconds, a zone suffix, a space instead of
`T`, year 0 and impossible dates are refused.

### Daylight saving

Twice a year a wall-clock time is ambiguous, and Go's `time.Date` leaves the
answer unspecified. `ParseLocal` decides it the way RFC 5545 calendars do, so
an event lands where the member's calendar app would put it:

- **Gap (spring forward).** When clocks jump from 02:00 to 03:00, 02:30 does
  not exist. It is read with the offset in force before the change, which
  names the instant the clock shows as 03:30. The time moves forward by the
  length of the gap; it is never refused, because the member picked it from
  a browser control that offered it.
- **Overlap (fall back).** When clocks go from 03:00 back to 02:00, 02:30
  happens twice. It names the first occurrence, the earlier instant.

Half-hour shifts (Lord Howe) and skipped days (Samoa, 30 December 2011) follow
the same rules and are tested.

Witmoot should replace `parseLocalTime` and `errLocalTime` in
`internal/forum/local_time.go` with `ParseFuture`, keeping its
`scheduleHorizon`. Two behaviours change: an unpadded hour such as
`2026-12-24T8:00`, which `time.Parse` let through, is now refused, and an
overlapping time is guaranteed to name the first occurrence. Polls and events
are the only current callers; any app that adds scheduling should use it.

## Controls

`RenderPreference` renders the account form. It accepts a same-origin action
and a CSRF field named `csrf` or `csrf_token`. Serve `ui/timezone.js` to add
suggestions and a "Use this device's timezone" button; it never saves on its
own. The form works without JavaScript.

## Testing with your driver

`displaytimetest.Run` checks the storage against your SQLite driver.
