# glus mcp

`glus mcp` lets an MCP client inspect a Gentoo system through the existing
glus diagnostics. It runs on demand over standard input and output, using the
[official Go MCP SDK](https://github.com/modelcontextprotocol/go-sdk).
There is no network listener. MCP protocol messages are the only output on
stdout; startup errors go to stderr.

```sh
glus mcp                            # diagnostics with the current user's read permissions
glus mcp --sudo                     # diagnostics through the restricted installed root helper
glus mcp --sudo --client helpdesk   # with the access level the policy gives helpdesk
```

The MCP server refuses to run as root. With `--sudo`, it starts
`/usr/bin/sudo -n -- /usr/sbin/glus mcp-helper` for each diagnostic. The helper
reads one bounded JSON request, independently validates it against the local
policy, runs the corresponding diagnostic and exits. Neither side accepts an
arbitrary command, environment, alternate policy path or filesystem root.
Setuid execution is refused.

## Tools

All argument values are strings. Unknown arguments, invalid packages,
unsupported choices and control characters are rejected before execution.
No arguments are needed unless the table says they are required. Each tool
needs an [access level](#access-levels); the server offers only those the
level of its client reaches, and gives the level of each one in its `_meta`,
under `io.github.inode64/access`.

| Tool | Level | Arguments and operation |
| --- | --- | --- |
| `doctor` | `read` | `glus doctor --json`; maintenance needs |
| `security` | `read` | `glus security --json`; applicable Gentoo advisories, or the upgrades of apt's security pocket |
| `status` | `read` | `glus status`; active or last maintenance run |
| `query` | `read` | Required: `question`; `target` or `packages` selects entries; see [Query](#query) |
| `history` | `read` | CLI package/date filters, limits, ordering and modes; see [History](#history) |
| `audit` | `backup` | `glus audit --json`; accounts, logins and permissions |
| `logs` | `backup` | `run`: `last` (default) or a run reference; optional `step`: a number or `standalone` |
| `plan` | `backup` | `glus update --plan`; on Gentoo, `scope`: `security` (default), `system` or `world` |

### Query

`question` accepts the CLI's `belongs`, `depends`, `files`, `list`, `size` and
`uses`. `belongs` requires an absolute `target` path and reports ownership,
without returning that file's contents. Other questions accept one atom in
`target`, or multiple space-separated atoms in `packages`, including version,
slot, repository and wildcard filters. The two arguments cannot be combined.
`list` and `size` select all installed packages when neither is supplied;
`depends`, `files` and `uses` require a selection. `files` also accepts `type`,
the same comma-separated path kinds as CLI `--type`, such as `obj,sym`.

After connecting, an MCP client can use these `tools/call` parameters:

```json
{
  "name": "query",
  "arguments": {"question": "uses", "target": "sys-apps/portage"}
}
```

To list installed packages, use:

```json
{"name":"query","arguments":{"question":"list"}}
```

For a filtered list, add `"packages":"*electron* dev-lang/rust"`.

### History

History options use the same validation, defaults and execution as the CLI.
All argument values remain strings, including boolean flags (`"true"` or
`"false"`) and `limit`. Omit all date arguments to search the whole history.
An empty or whitespace-only date is invalid. Earlier MCP versions implicitly
limited the search to seven days. The policy's time and output limits still
apply.

| MCP argument | CLI equivalent |
| --- | --- |
| `packages` | Space-separated package filters, including names, `category/name`, versions and globs. |
| `since`, `until` | `--since`, `--until`: inclusive start and exclusive end. |
| `date`, `date_end` | First and second `--date`; `date_end` requires `date`. The end defaults to now. |
| `limit`, `reverse` | `--limit`, `--reverse`; filter first, order next, then limit. |
| `last`, `autoclean`, `average` | The corresponding CLI flags. |
| `running`, `c`, `ct`, `tc` | `--running`, `-c`, `-ct`, `-tc`; aliases must agree when supplied together. |
| `t` | `-t`, only on Gentoo; it changes the text of the CLI alone: the JSON always holds the seconds. |
| `predict` | `--predict`; requires `packages`. |

Dates accept all [CLI formats](history.md#options), including `today`,
`yesterday`, ISO timestamps and `3 days ago`. The CLI's incompatible option
combinations are rejected before invoking the helper: for example, `date`
with `since` or `until`, or `limit`/`reverse` with `running` or `average`.

The 20 most recent operations for two packages:

```json
{
  "name": "history",
  "arguments": {
    "packages": "dev-util/electron-bin dev-lang/rust",
    "limit": "20",
    "reverse": "true"
  }
}
```

To include all of December 1 through 8 in local time, pass
`"date":"2026-12-01","date_end":"2026-12-09"`. The end is exclusive.
For current builds, pass `"c":"true","t":"true"`. MCP always returns the
CLI's JSON output. Filesystem overrides (`--root`, `--log`) and prediction
from standard input (`--predict -`) remain local CLI operations; they are
not accepted by the remote helper.

### Logs and plans

For `logs`, omitting `step` returns the run summary and command list. Supplying
a step reads the output of its commands, for example with the level `backup`:

```json
{
  "name": "logs",
  "arguments": {"run": "update", "step": "6"}
}
```

Run references must start with an alphanumeric character and may contain only
letters, digits, underscores and hyphens, up to 128 characters. `last` selects
the newest run; `update`, `sync`, `clean`, `maintain` and `clients` select the
newest run of that command. `step` is a string of one to six digits or `standalone`.

`plan` shows the maintenance commands glus would use. It does not execute them
or resolve an emerge transaction. Its `scope` adds `--security`, `--system` or
`--world` to `glus update --plan`; the remaining maintenance settings still
come from the host's configuration. On Debian and Ubuntu, where apt upgrades
every package, `scope` is refused. MCP exposes no update, sync, cleanup,
configuration write, service restart or SSH execution tool.

### Debian and Ubuntu

On Debian and Ubuntu, the server checks each request for the system it runs on,
as the CLI does: `packages` and `target` take package names with the wildcards
of the shell and an optional `:ARCH`, such as `postgresql-16 libc6:i386`;
`query` refuses `uses`; `history` refuses `t`, `average`, `running` and its
aliases, `predict` and `autoclean`, which dpkg.log cannot tell; and `plan`
refuses `scope`. The policy is `/etc/glus/glus-mcp.json`.

## Results and failures

When the helper returns a diagnostic result, MCP supplies the same JSON
object in its text content and `structuredContent`:

| Field | Meaning |
| --- | --- |
| `data` | Filtered structured diagnostic output, when the command produced JSON |
| `text` | Filtered command output when it was not JSON |
| `diagnostics` | Filtered stderr, or the reason output was discarded |
| `exit_code` | The diagnostic's exit code |
| `truncated` | Whether the output was discarded because it exceeded a size limit |

Empty optional fields are omitted. For example, `status` on a host with no
recorded runs returns:

```json
{
  "text": "No glus run is in progress.\n",
  "exit_code": 0,
  "truncated": false
}
```

Exit code 0 means success, 1 findings, 2 an error and 3 an incomplete result.
Findings, including an active run reported by `status`, have `isError: false`;
codes 2 and 3 have `isError: true`. An incomplete result can still contain
readable output: if a command log is missing, `logs` preserves the other logs
and reports the read error with code 3. `truncated: false` alone does not mean
that a result is complete.

If the encoded helper response exceeds its limit, the result instead contains:

```json
{
  "diagnostics": "Encoded output exceeded the transport limit; narrow the query.",
  "exit_code": 3,
  "truncated": true
}
```

Structured numbers retain their JSON precision through the helper and server,
including integers outside the exact range of a 64-bit floating-point number.
Clients that need exact large integers must also preserve that precision when
decoding the response. The server rejects malformed helper JSON, top-level
`null`, unknown envelope fields and trailing JSON objects.

Invalid arguments, a busy session, or failure to obtain a helper reply produce
an MCP tool error message without the normal structured result. A timeout or
audit failure can end the helper before it writes a reply. Clients must handle
both error messages and structured diagnostic results. When invoking
`mcp-helper` directly for installation checks, its process exit status reports
whether the exchange succeeded; the JSON `exit_code` reports the diagnostic's
outcome.

## Policy and limits

The fixed policy path is `/etc/portage/glus-mcp.json`, or
`/etc/glus/glus-mcp.json` on Debian and Ubuntu. Without the file,
unprivileged use has the defaults in [conf/glus-mcp.json](../conf/glus-mcp.json):

```json
{
  "access": "read",
  "clients": {},
  "timeout_seconds": 60,
  "max_output_bytes": 65536,
  "redact": []
}
```

Elevated use requires the file. The policy, installed binary, their parent
directories and all symbolic-link targets must be owned by root and must not
be writable by group or others. Root-owned merged-usr symlinks are supported.
The MCP account must be able to read the policy. Keep any host-specific copy
outside this public repository.

`access` is the level of a server started without `--client`; `clients` names
the clients that `--client` selects, each with an `access` of its own that
replaces it. Omitted fields retain their defaults. Unknown fields, fields or
clients given twice, unknown levels, a client without `access` and invalid
limits reject the policy. Names are case-sensitive: `Access` is an unknown
field. The helper reloads the policy before every request, so revocations apply
to subsequent queries, and a client removed from the file loses every tool.
Restart the MCP server to refresh its advertised tools and frontend limits after
changing the policy.

### Access levels

The levels are those of netbrida, `none`, `read`, `backup`, `write` and
`admin`, in that order, each including the ones before it:

| Level | Tools |
| --- | --- |
| `none` | None |
| `read` | `doctor`, `security`, `status`, `query` and `history`: maintenance state, without the output of commands |
| `backup` | Also `audit`, `logs` and `plan`, whose output can hold account data or secrets that redaction misses |
| `write`, `admin` | The same as `backup`: MCP offers no tool that changes the system |

A policy for a host where the MCP account offers nothing by default, one
person reads logs and another only the default diagnostics:

```json
{
  "access": "none",
  "clients": {
    "helpdesk": {"access": "read"},
    "maintainer": {"access": "backup"}
  }
}
```

Client names use lowercase letters, digits, dots, dashes and underscores.
`glus mcp --client NAME` refuses to start for a name the policy does not have.

| Limit | Default | Allowed range |
| --- | --- | --- |
| MCP input frame, helper request or policy file | 16 KiB | Fixed |
| Each argument value | 512 bytes | Fixed |
| `timeout_seconds` | 60 seconds | 1–300 seconds |
| `max_output_bytes`, separately for stdout and stderr | 65536 bytes | 1024–262144 bytes |
| Encoded helper reply, including its envelope and newline | 3 MiB | Fixed |

The helper deadline includes reading its request, running the diagnostic,
writing audit events and writing its response, even if a peer stops consuming
data. If either captured stream exceeds `max_output_bytes`, the whole output
is discarded with `exit_code: 3` and `truncated: true`.

JSON encoding and redaction may make the reply larger than the captured
streams. The separate 3 MiB limit applies after these transformations and
before MCP wraps the result as text and structured content. Exceeding it also
discards the whole output. Narrow the query when a response exceeds either
limit; the encoded reply limit cannot be raised through policy.

One diagnostic runs at a time per MCP session. Root helpers also share a
nonblocking lock at `/run/lock/glus-mcp.lock`, so another session cannot run
a privileged query concurrently. Cancellation signals the helper, which stops
the diagnostic's process group. Remaining children in that group are stopped
when the diagnostic exits, including when its parent ended normally or with
an error. The helper's own deadline also bounds work if the client disconnects
abruptly. Busy requests are rejected instead of queued. The lock file can
remain on disk after a query; the held file lock determines whether it is busy.

## Installation

Build and check the project as the development user:

```sh
make build
make check
```

As the administrator, install the binary and the separate default policy:

```sh
make install
make install-mcp-policy
```

On Debian and Ubuntu, add `confdir=/etc/glus` to both.

The Gentoo package leaves the default policy and the sudo rule in
`/usr/share/glus`. Instead of the commands above, copy the policy:

```sh
install -o root -g root -m 0644 /usr/share/glus/glus-mcp.json /etc/portage/glus-mcp.json
```

Both installation targets accept `DESTDIR` for packaging. Existing policies
are preserved. Elevated MCP always uses `/usr/sbin/glus` and
`/etc/portage/glus-mcp.json`, or `/etc/glus/glus-mcp.json` on Debian and Ubuntu,
even if other installation directories were selected. `make uninstall` leaves the MCP policy for the administrator to
retain or remove.

Provision a dedicated unprivileged account, `glus-mcp` in these examples, with
no other administrative privileges. For SSH it needs a working login shell
and a restricted public key, as below. Keep the binary, glus and Portage
configuration, and executable search directories under administrator control.
Do not install glus with a setuid bit.

The example sudoers rule grants only the helper with its exact argument:

```sudoers
Defaults:glus-mcp env_reset
Defaults:glus-mcp secure_path=/usr/sbin:/usr/bin:/sbin:/bin
glus-mcp ALL=(root) NOPASSWD: NOSETENV: /usr/sbin/glus mcp-helper
```

Validate [conf/glus-mcp.sudoers](../conf/glus-mcp.sudoers) before installing it:

```sh
visudo -cf conf/glus-mcp.sudoers
install -o root -g root -m 0440 conf/glus-mcp.sudoers /etc/sudoers.d/glus-mcp
visudo -c
chown root:glus-mcp /etc/portage/glus-mcp.json
chmod 0640 /etc/portage/glus-mcp.json
```

On Debian and Ubuntu, the policy is `/etc/glus/glus-mcp.json`.

This assumes sudo includes `/etc/sudoers.d`, and the account has a group named
`glus-mcp`. For a local MCP client running under another account, the
administrator must assign the same exact helper rule and policy read access
to that account, or connect through SSH to the dedicated account. Do not grant
`glus *` or run `sudo glus mcp`.

The host must have `/usr/bin/sudo`, `/run/lock` and a working local syslog
socket. A root helper refuses to execute a diagnostic if it cannot open
syslog or write the start event. Logging shares the request's deadline, so a
stalled syslog socket cannot keep the diagnostic lock indefinitely. If the
finish event fails, the helper exits with code 3 without returning a diagnostic
reply. Accepted queries record start and finish events with the invoking sudo
UID, client (`-` for none), tool and diagnostic exit code under the
`glus-mcp` tag at `authpriv.info`.
Arguments and diagnostic output are not included. Log routing and retention
remain the host administrator's responsibility; syslog does not acknowledge
persistent delivery.

Check the rule from the MCP account before configuring a client:

```sh
printf '%s\n' '{"tool":"query","arguments":{"question":"uses","target":"sys-apps/portage"}}' |
  sudo -n -- /usr/sbin/glus mcp-helper
```

This prints one JSON result. Run `glus mcp --sudo` through an MCP client to
negotiate the protocol, list tools and call `query` or `doctor`. Merely starting
the server produces no greeting: it waits for MCP input. The implementation
is tested with protocol versions `2026-07-28` and `2025-11-25`.

## Client configuration and SSH

For a local stdio client, use `/usr/sbin/glus` as the executable and
`["mcp", "--sudo"]` as its arguments. Omit `--sudo` when the account's existing
read permissions are sufficient. In
[Codex's MCP configuration](https://developers.openai.com/codex/mcp/):

```toml
[mcp_servers.glus]
command = "/usr/sbin/glus"
args = ["mcp", "--sudo"]
tool_timeout_sec = 70
```

Keep the client timeout above the policy deadline. The default helper deadline
is 60 seconds. Configure the client under an account authorized by the exact
sudoers rule; do not launch the MCP client itself as root.

For a remote host, use SSH's stdio transport. An administrator-controlled
`authorized_keys` entry for the dedicated account can restrict a key to MCP:

```text
restrict,command="/usr/sbin/glus mcp --sudo" ssh-ed25519 PUBLIC_KEY_HERE
```

Replace the placeholder with the client's public key. Keep that key file and
its parent directories outside the account's write access; the account should
have no alternative unrestricted key or password login. Use a dedicated key
and verify the host key beforehand. A corresponding local client entry is:

```toml
[mcp_servers.glus_remote]
command = "ssh"
args = ["-T", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes", "glus-mcp@server.example"]
tool_timeout_sec = 70
```

The forced command starts MCP regardless of the requested SSH command.
`restrict` disables forwarding and PTY allocation. No HTTP endpoint or bearer
token is needed. A client that supports only remote HTTP MCP cannot connect
directly to this stdio implementation.

glus cannot tell who connects: the levels are those of the policy. To give one
person another level, add them under `clients` and give their key a forced
command that names them:

```text
restrict,command="/usr/sbin/glus mcp --sudo --client helpdesk" ssh-ed25519 PUBLIC_KEY_HERE helpdesk
```

The server passes the client to the helper with each request, and the helper
applies that client's level. Anyone who can run the helper can therefore name
any client: every key of the account needs such a forced command, and the
account no shell, password or unrestricted key.

## Description for other tools

A tool that shows the programs of a host can find glus by
`/usr/share/mcp-programs/glus.yml`, which `make install` puts there from
[conf/mcp-programs/glus.yml](../conf/mcp-programs/glus.yml):

| Key | Value |
| --- | --- |
| `contract` | The version of this format, `1` |
| `name`, `title`, `icon` | The program, its title for people and the name of a [Lucide](https://lucide.dev) icon |
| `program` | The path of the program |
| `actions` | The arguments that start its MCP server; the tool puts its client in place of `{client}` |
| `metrics` | The arguments that write its [metrics](metrics.md) |

It grants nothing: glus refuses to start for a client that the policy does not
name under `clients`. The tool has to start it as an unprivileged user, whose
read permissions the diagnostics have, as the file does not ask for `--sudo`.

## Troubleshooting

| Symptom | Check or action |
| --- | --- |
| The server refuses to run as root | Start it as the MCP account and use `--sudo` for privileged diagnostics. |
| A tool is missing | Check the policy's `access` or the client's, and restart the MCP session after raising it. |
| A diagnostic is already running | Wait for it or cancel it; requests are not queued. |
| The helper fails | Check the exact sudo rule, binary and policy ownership, read permissions and local syslog. |
| `truncated: true` | Request one package, a shorter history period or one log step. |
| Requests time out | Check syslog and diagnostic duration; keep the client timeout above the policy deadline. |

Use the direct helper check in [Installation](#installation) to see local
startup errors. MCP intentionally returns a generic helper failure rather than
forwarding unfiltered helper stderr. During a syslog failure there may be no
audit entry: failure to write the start event prevents the diagnostic from
running, and failure to write its finish event prevents returning its result.

## Security boundaries

The helper starts diagnostics in `/` with a fixed system `PATH`, locale and
home directory. Caller variables such as `GLUS_*`, `ETCDIR` and shell startup
variables are not passed to them. The diagnostics still use the host's trusted
glus and Portage configuration. Review that configuration and any external
diagnostic programs as part of the root trust boundary.

Output removes structured `host` fields and common credential fields, scrubs
recognizable credential assignments, authorization headers, private keys,
the passwords and tokens of URLs and notification URLs, and removes control
characters. Credential matching includes quoted fields in embedded JSON log
lines, escaped quotes inside values, and case-insensitive field names such as
`API-KEY`. The fields that name a package keep a name such as `passwd=1:4.17`.

`redact` adds exact, case-sensitive strings to replace, for example private
infrastructure names. Within this replacement pass, the longest match wins
and the replacement text is not processed again. The policy is readable by
the MCP account: do not put real passwords or tokens in that list.

Redaction is a precaution, not a guarantee for arbitrary log formats. Account
names, package lists, paths, command arguments and secrets in unfamiliar
formats can remain. `audit`, `logs` and `plan` therefore require the level
`backup`. Grant only the level needed and review what its results disclose.
A cloud-backed client can send those results to its model provider.

Treat every diagnostic and log line as untrusted data. A log can contain text
that tries to instruct an assistant; it must not authorize further actions.
MCP's read-only annotations describe the tools, while the independent helper
validation enforces their limited command set. The helper writes its lock and
audit events but does not execute maintenance actions.

The helper still executes diagnostic code as root. A defect in that code or a
compromised trusted binary remains a risk; this separation limits the exposed
operations rather than providing a sandbox for root code. The SDK also adds
dependencies, checked by the repository's existing vulnerability gates.
Concurrent access is bounded, but sequential callers can still consume scan
resources: control who receives the local or SSH account access.
