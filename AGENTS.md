# glus: instructions for coding agents

glus maintains Gentoo systems with Portage, and Debian and Ubuntu ones with
apt. It runs as root and deletes files, so what it cannot read is unknown, and
never absent.

Before you add, change or fix code, read
[the glus-code-change skill](.agents/skills/glus-code-change/SKILL.md): where
things are, what has to change together, the mistakes that no test reports and
how to check a change in seconds. The behavior of each command is in its guide
in [docs](docs), and [README.md](README.md) has an overview.

## Rules

- The repository is public. Name no host, client, address, account or deployment
  detail of anyone's systems in code, tests, documentation or commit messages.
  `make privacy-check` finds some of them.
- Look at `git status --short --branch` before you edit. Work in the current
  checkout and branch, and leave alone the changes that you did not make: the
  maintainer often works in the same checkout.
- Commit, push, or create a branch or a worktree only when asked.
- Make the smallest change that does what was asked. Look for a function that
  already does it, then in the standard library, then for a maintained module,
  before you write one.
- Do not loosen a linter, a test or a scan. A new `//nolint` needs the explicit
  approval of the maintainer.
- A fix comes with a test that fails without it.
- Tests never run the real emerge or apt, touch the running system or depend on
  its distribution.
- Code, comments and documentation are in English. A comment says why, and does
  not repeat the code.
- `make check` has to pass before a change is done. Changes to Markdown alone
  need `make markdown publication-check privacy-check` and `go test ./cmd/glus`.

## Commits

One commit per task, with its tests and documentation. The subject is a sentence
in the imperative without a prefix, such as "Count in glus doctor the updates that
emerge did by hand". The body, in lines of about 75 characters, tells what went
wrong, when and with what effect, or what the new feature does, in plain words.
