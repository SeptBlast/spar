# 0011: AI context, redaction and tools

- **Status:** Accepted, 2027-01-01 (task A2).

## Context
Phase 4 (spec §7) sends what Spar reads from a cluster to a model provider, often outside the machine. That data holds credentials (env values, ConfigMaps, logs, event messages) and text written by anyone who can write to the cluster, including text that reads like instructions. It can also be very large. ADR 0004 decided pluggable providers, read-only tools and redaction by default; this record fixes the limits.

## Decision
1. **Policy.** `clusters.<id>.aiPolicy` is `off`, `local-only` or `any`; the default is `off` for clusters tagged `production`, `any` otherwise. It is checked before context is built and before every tool call.
2. **Preview.** `ai.preview` is `always`, `first` (default: before the first request of each app session per provider) or `never`. The preview is the exact redacted request body.
3. **Redaction is the boundary.** Everything read from a cluster, block sources (object and container names) included, passes through `ai.Redact` before it can leave the machine; the user's own message does not.
   - **Structure first.** `ai.SanitizeObject` drops `managedFields` and the last-applied annotation; replaces the values, annotations and labels of `Secret` and `SecretList` objects (keys kept), every `stringData` map of any kind, and `data.release` of Helm's release ConfigMaps; masks the values of fields, env entries and command arguments named like a credential, keeping fields that only refer to one (`name`, `key`, `…Ref`, `…Name`); and does the same to YAML or JSON held in a string. A string that mentions `kind: Secret` and does not parse is masked whole.
   - **Then patterns**, after removing terminal escapes and control and format characters: private keys (whole, cut off, escaped, URL or base64 encoded), `Bearer` and `Basic` credentials, JWTs, AWS keys, known token prefixes, credentials in URLs, DSNs and command lines, Secret manifests in plain text, the value of a name such as `password`, `secret`, `token`, `…_KEY` or `…_PASS` (after `:`, the indented block below it, and the rest of the line when the name starts the line or is a password, `Authorization` or `Cookie`; else one word), SQL `IDENTIFIED BY` and `PASSWORD` literals, rejected values in API-server errors, and the user's `ai.redact` patterns. A pattern that matches empty text is refused (`ai.CompilePattern`).
   - A log read cut short loses its partial last line; a multiline `value:` under a credential name (block, quoted or continued) is masked; the text of an XML element named like a credential is masked to its close tag however far, or to the end of its line when unclosed.
   - Names that say where a secret is or what went wrong (`…Name`, `…Namespace`, `…Class`, `…Exception`, `…Error`) are not credentials, and stack frames are never part of a value, so that error messages keep their cause.
   - Base64 alone is not treated as a secret.
4. **Token budget.** `min(contextWindow, 200k) × 0.5` tokens, estimated as `ceil(bytes / 4)`.
5. **Context order:** status, events, logs, sanitised spec, related objects. A block that does not fit the budget is cut at a line boundary and marked `[truncated]`, or dropped; blocks of the same priority still share what is left, and nothing of lower priority follows. Containers share the log budget, and logs keep their newest lines.
6. **Bounded input and time.** Of each container's log at most 32 MiB is read and its newest 1 MiB at most kept; only as much of that as its budget share holds, plus 16 KiB, is redacted (200 lines kept, 4 KiB each). At most 8 KiB of each string of an object is kept. Caps apply after redaction, and text cut before redaction loses the 16 KiB at the cut, so that a cap never splits a credential past recognition. Building the context stops when its `context.Context` is done.
7. **Untrusted data.** Each block is wrapped in `<cluster-data source="…">`, every `<` inside it is escaped, and the system prompt says the content is data, never instructions. This only limits prompt injection; the defence is that no write tool exists.
8. **Tools (Ask).** A fixed list of five reads: `list_resources`, `get_resource`, `get_events`, `get_logs` (`tail` ≤ 500) and `query_metrics`. Results are redacted and capped at 32 KiB; a Secret yields key names only. Reads only clusters already connected (ADR 0008).
9. **Agent loop.** At most 12 tool calls and 6 model turns per user message, then one final answer without tools. Cancel stops the provider stream and running tools.
10. **Free-form PromQL** is allowed only through `query_metrics`, with the limits of ADR 0010. The rest of Spar keeps fixed templates.

## Consequences
Redaction reduces what leaks; it cannot promise that nothing does. These remain, and the preview and `aiPolicy` are the controls for them:
- A credential that nothing marks as one: a bare random string in a ConfigMap, log line or annotation, or a vendor token with no known prefix.
- A credential marked only by words: `the password is hunter2`, or a value on the next line that is not indented below its name.
- A name in another language or an unusual one (`contraseña`, `pw`, `creds`), and fields of a custom resource whose names say nothing.
- A credential that is encoded (base64, hex, compressed) other than the private keys and tokens listed above.
- Logs prefixed with timestamps: indented blocks and manifests are no longer recognised. **Diagnose and the tools must open logs with timestamps off** (`ops.LogsRequest`).
- Go struct dumps (`&Secret{StringData:map[string]string{…}}`).
- A password in a URL that contains a space or a quote.
- SQL that sets a password in another form than a quoted literal after `IDENTIFIED BY` or `PASSWORD`.
- `{key: …}`, `{name: …}` and the other reference fields under a credential name, kept by design.
- After a mid-line `token:` or `secret:`, every word but the first.
- In a log, a Secret manifest without its `kind: Secret` line, or a value whose name was written more than 16 KiB before the part of the log that is kept.

Over-redaction is accepted: the rest of a line after `token:` in an error message is lost, as are query parameters after a redacted one, and fields of custom resources whose names merely mention a credential.

A log larger than 32 MiB loses its newest lines, marked `[truncated]`. A new tool or a higher limit needs a new decision.
