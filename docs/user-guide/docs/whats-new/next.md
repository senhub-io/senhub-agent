# Next (unreleased)

Nothing released yet since 0.7.3. Changes land here as they are merged.

- **Logs: a credential written inside a URL path is masked.** A probe that logs its target, such as `http_check` on a failed request, wrote a pair like `/token: <value>` or `/key=<value>` in a URL path in clear, and so did Go's copy of the same URL with its spaces encoded as `%20`. Such a pair is now masked like the same pair in plain text. A word after a credential name in a URL path is masked too, even when it is not a secret (`/api/session: created`).

- **Log files: the documentation says what happens to a line longer than `max_bytes_per_line`.** Such a line is cut to that size and its end is lost; the record carries no mark of the cut. The sentence "no line is dropped" is about multiline folding only.
