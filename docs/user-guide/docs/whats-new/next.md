# Next (unreleased)

Nothing released yet since 0.7.3. Changes land here as they are merged.

- **Logs: a credential written inside a URL path is masked.** A probe that logs its target, such as `http_check` on a failed request, wrote a pair like `/token: <value>` or `/key=<value>` in a URL path in clear, and so did Go's copy of the same URL with its spaces encoded as `%20`. Such a pair is now masked like the same pair in plain text. A word after a credential name in a URL path is masked too, even when it is not a secret (`/api/session: created`).

- **Log files: the documentation says what happens to a line longer than `max_bytes_per_line`.** Such a line is cut to that size and its end is lost; the record carries no mark of the cut. The sentence "no line is dropped" is about multiline folding only.

- **System journal: no lines are lost while the agent is stopped.** The `linux_logs` probe started reading the journal at "now" at every start, so lines written while the agent was stopped were never collected. At host shutdown, the agent stops before the other services, and journald keeps writing until "Journal stopped": these last lines were lost. The probe now saves its journal position in the state directory and resumes right after it at the next start. On a host with a persistent journal, the lines of the shutdown are collected after the restart. If journalctl refuses the saved position, the probe resumes from now and logs a warning.
