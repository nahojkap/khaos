# Spec: node tags and agent credentials

Implements [ADR 0005](../adr/0005-agent-credentials.md). Tests: `tests/agents.sh`
(`make demo-agents`, part of `make demo`), numbered as in §9.

## 1. Terms

- **Provider:** `claude`, `copilot`, `codex`, `gemini`.
- **Store:** `$STATE_DIR/agents/` on a host, written only by its node manager.
- **Scope:** which nodes a stored provider is meant for: a tag and/or a regular
  expression, kept with it.
- **Selection:** `--tag T` / `--applies-to REGEX` on `agent push|clear`: the nodes acted
  on now.

## 2. Command line

### 2.1 `node add`

| Option | Label | Rules |
|---|---|---|
| `--tag a,b` (repeatable) | `khaos.tags=a,b` | each `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`; sorted, no duplicates; at most 16; empty parts refused |
| `--no-tags` | (none) | only with `--replace`; not with `--tag` |
| `--agents all\|none\|P[,P…]` | `khaos.agents=…` (always set) | providers only, sorted; default `all` |

`--replace` keeps the tags and `--agents` unless given. `node info` shows `tags:` and
`agents:` (`--machine`: `tags=`, `agents=`); `node list` has a `TAGS` column.

### 2.2 `agent` (new)

| Command | Where | Does |
|---|---|---|
| `agent set P [--value-file F\|-] [--tag T] [--applies-to RE]` | host, `-H` | store P (scope from the options), then push to every node |
| `agent remove P` | host, `-H` | delete P from the store, then push to every node |
| `agent list` | host, `-H` | providers (variable, fingerprint, set, by, scope), nodes (`--agents`, what they have) |
| `agent push [--tag T] [--applies-to RE]` | host, `-H` | push to the picked nodes |
| `agent clear [--tag T] [--applies-to RE]` | host, `-H` | delete the file from the picked nodes |
| `agent login claude [--to IDS] [--tag T] [--applies-to RE]` | host only | login container, paste, `agent set claude`; then the `--to` hosts |
| `agent share P --to IDS [--tag T] [--applies-to RE]` | host only | this host's value as `agent set P` on the `--to` hosts |

- `--tag` and `--applies-to` at most once each; both given: both must match.
- `--applies-to`: 1–256 characters, one line, must compile (`[[ =~ ]]` status 2 means
  it doesn't); matched as `^(RE)$` against the node name.
- `--to`: `ID[,ID…]`, digits only, never this host's ID.
- Without `--value-file`, `agent set` asks on `/dev/tty` (hidden), once even for several
  `-H` hosts; no terminal: refused. `--value` on the command line works, with a warning
  (shell history, `ps`).

## 3. Values

- Every value: `^[A-Za-z0-9._~+/=-]{8,4096}$` (so the env file needs no escaping).
- `claude`: `sk-ant-oat…` → `CLAUDE_CODE_OAUTH_TOKEN`, `sk-ant-api…` →
  `ANTHROPIC_API_KEY`, anything else refused.
- `copilot`: `ghp_…` refused (Copilot doesn't take classic tokens) → `COPILOT_GITHUB_TOKEN`.
- `codex`: only `[A-Za-z0-9_-]` (what `codex login --with-api-key` takes) → `OPENAI_API_KEY`.
- `gemini` → `GEMINI_API_KEY`.

## 4. Store

- `agents/` 0700 root, never a symlink (nor `agents/nodes`); one lock (`.lock`, fd 7)
  around every change and push.
- `agents/P`: `VAR=value\n`, 0600; written to `.P.new`, then renamed.
- `agents/P.meta`: lines `set=<date -Is>`, `by=<caller>` (`host:<user> -`, or the SSH
  caller's `IP SHA256:…` — `KHAOS_CLIENT`, set by `nodemgr-run`), `tag=`, `re=`.
- `agents/nodes/<node>`: `P <fingerprint>` lines, what the node was last given;
  deleted on `node remove --purge` and when the node gets nothing.
- Fingerprint: the first 12 hex digits of the value's sha256. No command prints a value.

## 5. Push (one node)

A node gets P when: P is stored, the node's `khaos.agents` wants it, and the node is in
P's scope. For a running node:

1. Some providers: their `export VAR='value'` lines (and a header) on stdin to
   `docker exec -i -u <user> -w / <node> sh -c "$AGENT_WRITE"`: `umask 077`, the home
   from `getent passwd $(id -u)`, `mkdir -p ~/.config/khaos`, write `.agents.env.new`,
   rename to `agents.env`. None: `rm -f` that file.
2. codex given: the key on stdin to `codex login --with-api-key` (`umask 077`), if the
   node has `codex`. Not given, but the record says it was: `codex logout`.
3. Write the record (or delete it), print `  <node>: <providers>` / `none` /
   `none (--agents none)`.

A stopped node: `  <node>: not running — skipped`, and the command exits non-zero (the
store change, if any, stays). `agent clear` also runs `codex logout` where the record
had codex.

## 6. The node manager's gate (`nodemgr-run`)

- `unset KHAOS_AGENT_VALUE` first; `KHAOS_CLIENT=$(client)` exported.
- The host: every `agent` sub-command (`login-create` and `login-done` too).
- Remote: `agent set|remove` (with a provider), `list` (no arguments), `push`, `clear`;
  `--value-file` refused (resolved on the client); anything else denied.
- The audit line shows `--value <redacted>`; then `--value V` is taken off the
  arguments into `KHAOS_AGENT_VALUE` (more than one `--value`: denied).
- `khaos-nodes.sh agent set` takes the value only from `KHAOS_AGENT_VALUE`; a `--value`
  reaching it is refused.

## 7. Login container

- `agent login-create claude` (trust `host` only): needs `NODE_PROXY`; `NODE_IMAGE`
  must exist and not be the controller's or the manager's image. Removes an old login
  container (refused if a container with that name isn't labelled `khaos.node=login`).
  Warns if the proxy isn't running, or (allowlist) doesn't cover `claude.ai`,
  `platform.claude.com`, `api.anthropic.com`.
- `docker create -it --name khaos-agent-login --label khaos.node=login`, khaos network,
  CoreDNS, the proxy settings, `--user 1000:1000 -e HOME=/tmp -w /tmp --read-only
  --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges --pids-limit 256
  --entrypoint /usr/local/bin/claude`, command `setup-token`. No bind mounts.
- `agent login-done` (trust `host`): `docker rm -fv` (the image's anonymous volume too).
- The host side needs a terminal (stdin and stdout); runs `login-create`, sets an EXIT
  trap for `login-done`, attaches with `docker start -ai`, asks on `/dev/tty`, sends
  `agent set claude --value …` with the given scope, then `login-done`, then `--to`.

## 8. Docs, invariants

- `khaos-nodes.sh` usage; README "Coding agents"; CLAUDE.md invariant; this spec and
  the ADR.
- `khaos-node` image: Codex (static binary) and Gemini (npm tarball, Debian Node.js),
  pinned by sha256 / sha512 integrity; `/etc/gemini-cli/settings.json` turns off
  Gemini's update checks; `/etc/profile.d/khaos-agents.sh`. The controller and node
  manager images get none of it.

## 9. Tests

1. `node add --tag`: sorted, no duplicates; in `node info` (and `--machine`), `node list`.
2. Bad tags (case, `_`, leading/trailing `-`, empty parts, spaces, too long, 17 tags),
   `--tag` with `--no-tags`, `--no-tags` without `--replace`: refused, node unchanged.
3. `--replace` keeps tags; `--tag` replaces; `--no-tags` clears.
4. Tags from a remote caller (ctl).
5. `agent set claude`: store layout (0700/0600 root), value in the file; every node but
   the `--agents none` one has it in a login shell (file 0600, the user's), not in a
   non-login one; `--agents` sorted, default `all`, in `node info`.
6. The value isn't in `docker inspect` (nodes, manager), the audit log (redacted there),
   `agent list` or the command's output.
7. Scopes: `--tag`, `--applies-to`, both; a node's `--agents` still counts; codex logged
   in where it's given (and nothing in `~/.codex` writable by others), not elsewhere;
   push keeps to the scopes; `agent list` scopes and per-node lines; bad regex, too long,
   bad tag, repeated `--tag`, unknown option: refused.
8. Setting again replaces the scope (out-of-scope nodes lose it).
9. Bad values per provider, unknown provider, empty value, unreadable file, no terminal:
   refused, store unchanged; `--value` on the command line warns.
10. A stopped node: skipped, non-zero, marked `old`; keeps its file; a push updates it.
    An API key goes to `ANTHROPIC_API_KEY`, and the old variable goes.
11. `node add` pushes at once; `--replace` keeps `--agents`; `--agents none` removes the
    file; bad `--agents` refused.
12. `agent remove`: from the store and every node (codex logged out); refused when not
    stored, with options, for unknown providers.
13. `agent clear`: only the picked nodes; `agent list` shows `missing`; store unchanged.
14. Remote (ctl): set (with scope), list (`by` = ctl's address and key), push; the gate
    refuses `--value-file`, two `--value`s, `share`, `login-create`, missing provider,
    `list` with arguments; a `--value` reaching `khaos-nodes.sh` refused; `agent login`
    from ctl refused.
15. `node remove --purge` drops the node's record.
16. `agent login`: other providers, no terminal, `--to` this host or not digits,
    `--value`: refused; `login-create`/`login-done` refused remotely and for remote
    trust; `share` refused remotely, without `--to`, to this host, when not stored.
17. The login container's settings (user, entrypoint, command, read-only, capabilities,
    `no-new-privileges`, TTY, label, not privileged, only the khaos network, no binds,
    the proxy); `login-done` removes it; a foreign container with its name is left alone.
18. `agent login claude --applies-to ta` on a terminal (`script`), with a stand-in
    `claude` as `khaos-node:latest`: it ran `setup-token` as UID 1000 with the proxy; the
    pasted token is stored (scope kept), pushed, not echoed; the container is gone.

`make demo` also checks that `codex` and `gemini` run in a node (not in `ctl` or the
node manager, nor Node.js), Gemini's update checks are off, and neither binary is
writable by the login user.

## 10. Non-goals

- Sharing browser (refreshing OAuth) logins between nodes.
- Revoking credentials with the providers.
- Giving credentials to the node's app process (only SSH login shells get them).
- A login container for copilot, codex or gemini (their tokens/keys are pasted).
