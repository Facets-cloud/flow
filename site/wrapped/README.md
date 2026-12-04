# Flow Wrapped site

Static, no build step, no backend. `index.html` is the landing page, `story.html` the player.

## Run locally

```bash
cd site/wrapped
python3 -m http.server 8000
# landing:  http://localhost:8000/
# sample:   http://localhost:8000/story.html?sample=1
```

## Payload link

`flow wrapped` opens `story.html#d=<payload>`, where `<payload>` is the
v1 recap JSON (`{"v":1,"tasks":…}`) encoded as UTF-8 then base64url without padding.
The data stays in the fragment, so it never reaches the server; the page wipes it from
the address bar on load.

- missing or unreadable `#d=`, or `v` other than 1 → `index.html#error=bad-link`
- fewer than 10 tasks → `index.html#empty=<n>&year=<y>`
- any other field may be missing or malformed; cards without their data are skipped

The landing page's drop zone reads a `wrapped.json` in the tab and opens the same link.

## Hosting

Any static host. Pages set their own CSP (`<meta>`): only same-origin scripts, no
`connect-src`, no third-party requests, no cookies or storage. A meta CSP cannot set
`frame-ancestors`; set `Content-Security-Policy: frame-ancestors 'none'` as a response
header on the host if it supports custom headers.
