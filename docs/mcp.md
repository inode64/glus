# glus mcp

`glus mcp` lets an MCP client inspect a Gentoo system through the existing
glus diagnostics. It runs on demand over standard input and output, using the
[official Go MCP SDK](https://github.com/modelcontextprotocol/go-sdk).
There is no network listener. MCP protocol messages are the only output on
stdout; startup errors go to stderr.

```sh
glus mcp          # diagnostics with the current user's read permissions
glus mcp --sudo   # diagnostics through the restricted installed root helper
```

The MCP server refuses to run as root. With `--sudo`, it starts
`/usr/bin/sudo -n -- /usr/sbin/glus mcp-helper` for each diagnostic. The helper
reads one bounded JSON request, independently validates it against the local
policy, runs the corresponding diagnostic and exits. Neither side accepts an
arbitrary command, environment, alternate policy path or filesystem root.
Setuid execution is refused.

## Tools

All argument values are strings. Unknown arguments, invalid package atoms,
unsupported choices and control characters are rejected before execution.
No arguments are needed unless the table says they are required.

| Tool | Enabled by default | Arguments and operation |
| --- | --- | --- |
| `doctor` | Yes | `glus doctor --json`; maintenance needs |
| `security` | Yes | `glus security --json`; applicable Gentoo advisories |
| `status` | Yes | `glus status`; active or last maintenance run |
| `query` | Yes | Required: `question` (`belongs`, `depends`, `files` or `uses`) and `target` (path or package atom) |
| `history` | Yes | `since`: `1d`, `7d` (default) or `30d`; package merges and removals |
| `audit` | No | `glus audit --json`; accounts, logins and permissions |
| `logs` | No | `run`: `last` (default) or a run reference; optional `step`: a number or `standalone` |
| `plan` | No | `scope`: `security` (default), `system` or `world`; `glus update --plan` |

For `query`, `belongs` requires an absolute path and reports package ownership,
without returning that file's contents. The other questions require a package
atom. For example, `{"question":"uses","target":"sys-apps/portage"}`.
Run references for `logs` must start with an alphanumeric character and may
contain only letters, digits, underscores and hyphens, up to 128 characters.

`plan` shows the maintenance commands glus would use. It does not execute them
or resolve an emerge transaction. MCP exposes no update, sync, cleanup,
configuration write, service restart or SSH execution tool.

Each completed tool call returns the same JSON object as text and as MCP
structured content. `data` contains structured diagnostic output when
available; otherwise `text` contains its text. `diagnostics` contains stderr.
`exit_code` preserves glus's result: 0 success, 1 findings, 2 error and
3 incomplete. Findings are not MCP tool errors; codes 2 and 3 are.

## Policy and limits

The fixed policy path is `/etc/portage/glus-mcp.json`. Without the file,
unprivileged use has the defaults in [conf/glus-mcp.json](../conf/glus-mcp.json):

```json
{
  "tools": ["doctor", "security", "status", "query", "history"],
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

`tools` replaces the default list; an empty list disables all tools. Omitted
fields retain their defaults. Unknown fields, duplicate tool names and
invalid limits reject the policy. The helper reloads it before every request,
so revocations apply to subsequent queries. Restart the MCP server to refresh
its advertised tools and frontend limits after changing the policy.

Each input frame and helper request is limited to 16 KiB, and each argument to
512 bytes. `timeout_seconds` must be between 1 and 300 and includes reading
the helper request and writing its response, even if the client stops reading.
`max_output_bytes` is
the captured byte limit for each of stdout and stderr, between 1024 and
262144. If either stream exceeds it, the entire diagnostic output is discarded
with `exit_code: 3` and `truncated: true`; partial secrets are not returned.
JSON encoding and redaction may make the final response larger than the raw
capture limit. The complete helper response also has a 3 MiB transport limit;
exceeding it discards the output with `exit_code: 3` and `truncated: true`.
Narrow the query when a response exceeds either limit.

One diagnostic runs at a time per MCP session. Root helpers also share a
nonblocking lock at `/run/lock/glus-mcp.lock`, so another session cannot run
a privileged query concurrently. Cancellation signals the helper, which stops
the diagnostic's process group. Its own deadline also bounds work if the
client disconnects abruptly. Busy requests are rejected instead of queued.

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

Both installation targets accept `DESTDIR` for packaging. Existing policies
are preserved. Elevated MCP always uses `/usr/sbin/glus` and
`/etc/portage/glus-mcp.json`, even if other installation directories were
selected. `make uninstall` leaves the MCP policy for the administrator to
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

This assumes sudo includes `/etc/sudoers.d`, and the account has a group named
`glus-mcp`. For a local MCP client running under another account, the
administrator must assign the same exact helper rule and policy read access
to that account, or connect through SSH to the dedicated account. Do not grant
`glus *` or run `sudo glus mcp`.

The host must have `/usr/bin/sudo`, `/run/lock` and a working local syslog
socket. A root helper refuses to execute a diagnostic if it cannot open
syslog or write the start event. Logging shares the request's deadline, so a
stalled syslog socket cannot keep the diagnostic lock indefinitely. If the
finish event fails, the helper reports an incomplete request. Accepted queries
record start and finish events with the invoking
sudo UID, tool and exit code under the `glus-mcp` tag at `authpriv.info`.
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

## Security boundaries

The helper starts diagnostics in `/` with a fixed system `PATH`, locale and
home directory. Caller variables such as `GLUS_*`, `ETCDIR` and shell startup
variables are not passed to them. The diagnostics still use the host's trusted
glus and Portage configuration. Review that configuration and any external
diagnostic programs as part of the root trust boundary.

Output removes structured `host` fields and common credential fields, scrubs
recognizable credential assignments, authorization headers, private keys,
URL passwords and notification URLs, and removes control characters. `redact`
adds exact strings to replace, for example private infrastructure names.
Overlapping strings prefer the longest match; replacements are applied once
and do not rewrite their own markers. The policy is readable by the MCP
account: do not put real passwords or tokens in that list.

Redaction is a precaution, not a guarantee for arbitrary log formats. Account
names, package lists, paths, command arguments and secrets in unfamiliar
formats can remain. `audit`, `logs` and `plan` therefore require explicit
policy opt-in. Enable only the tools needed and review what their results
disclose. A cloud-backed client can send those results to its model provider.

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
