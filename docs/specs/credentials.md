# Spec: node tags and credentials

Tests: `tests/creds.sh`
(`make suite SUITE=creds`, part of `make demo`), numbered as in §9.

## 1. Terms

- **Provider:** `claude`, `copilot`, `codex`, `gemini`, `github`.
- **Store:** `$STATE_DIR/creds/` on a host, written only by its node manager.
- **Scope:** which nodes a stored provider is meant for: a tag and/or node names or
  globs, kept with it.
- **Selection:** `--tag T` / `--nodes LIST` on `cred push|clear`: the nodes acted
  on now.

## 2. Command line

### 2.1 `node add`

| Option | Label | Rules |
|---|---|---|
| `--tag a,b` (repeatable) | `khaos.tags=a,b` | each `^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`; sorted, no duplicates; at most 16; empty parts refused |
| `--no-tags` | (none) | only with `--replace`; not with `--tag` |
| `--creds all\|none\|P[,P…]` | `khaos.creds=…` (always set) | providers only, sorted; default `all` |

`--replace` keeps the tags and `--creds` unless given. `node info` shows `tags:` and
`creds:` (`--machine`: `tags=`, `creds=`); `node list` has a `TAGS` column.

### 2.2 `cred` (new)

| Command | Where | Does |
|---|---|---|
| `cred set P [--value-file F\|-] [--tag T] [--nodes LIST]` | host, `-H` | store P (scope from the options), then push to every node |
| `cred remove P` | host, `-H` | delete P from the store, then push to every node |
| `cred list` | host, `-H` | providers (variable, fingerprint, set, by, scope), nodes (`--creds`, what they have) |
| `cred push [--tag T] [--nodes LIST]` | host, `-H` | push to the picked nodes |
| `cred clear [--tag T] [--nodes LIST]` | host, `-H` | delete the file from the picked nodes |
| `cred login claude [--to IDS] [--tag T] [--nodes LIST]` | host only | login container, paste, `cred set claude`; then the `--to` hosts |
| `cred share P --to IDS [--tag T] [--nodes LIST]` | host only | this host's value as `cred set P` on the `--to` hosts, with its scope here (`--tag`/`--nodes`: only those instead) |

`set`, `remove`, `list`, `push` and `clear` run in the node manager as `khaos`
(`internal/cred`, `internal/grant`), and so do what `node add` gives a new node and the
login container (`login-create`, `login-done`); `login`, `share` and the prompt are
still `khaos`'s on the host.

- `--tag` and `--nodes` at most once each; both given: both must match.
- `--nodes`: comma-separated node names or globs, each `^[a-z0-9*?-]{1,63}$` (`*` any
  characters, `?` one; no brackets, no regular expressions); no empty parts; at most 32;
  duplicates dropped, order kept. A node is picked when its whole name matches any of
  them (`[[ $name == $glob ]]`). `cred list` shows it as `nodes named a or b*`.
- `--to`: `ID[,ID…]`, digits only, never this host's ID.
- Without `--value-file`, `cred set` asks on `/dev/tty` (hidden), once even for several
  `-H` hosts; no terminal: refused. `--value` on the command line is refused (it would be in `ps` and the shell history).

## 3. Values

- Every value: `^[A-Za-z0-9._~+/=-]{8,4096}$` (so the env file needs no escaping).
- `claude`: `sk-ant-oat…` → `CLAUDE_CODE_OAUTH_TOKEN`, `sk-ant-api…` →
  `ANTHROPIC_API_KEY`, anything else refused.
- `copilot`: `ghp_…` refused (Copilot doesn't take classic tokens) → `COPILOT_GITHUB_TOKEN`.
- `codex`: only `[A-Za-z0-9_-]` (what `codex login --with-api-key` takes) → `OPENAI_API_KEY`.
- `gemini` → `GEMINI_API_KEY`.
- `github`: `github_pat_…`, `ghp_…` or `gho_…` → `GH_TOKEN`; anything else refused (`ghu_`,
  `ghs_` expire within hours, `ghr_` refreshes them).

## 4. Store

- `creds/` 0700 root, never a symlink (nor `creds/nodes`); one lock (`.lock`, fd 7)
  around every change and push.
- `creds/P`: `VAR=value\n`, 0600; written to `.P.new`, then renamed.
- `creds/P.meta`: lines `set=<date -Is>`, `by=<caller>` (`host:<user> -`, or the SSH
  caller's `IP SHA256:…` — `KHAOS_CLIENT`, set by the gate), `tag=`, `nodes=`.
- A scope that can't be read — no `P.meta`, a key there other than `set`, `by`, `tag`
  and `nodes` (such as the old `--applies-to`'s `re=`), a key twice, or a bad tag or
  glob — matches no node, never every node, and `cred list` says so, until P is set
  again. A `P` that isn't one `VAR=value` line valid for P is given to no node either.
- A value is the whole rest of its line, a trailing `=` too.
- `creds/nodes/<node>`: `P <fingerprint>` lines, what the node was last given;
  deleted on `node remove --purge` and when the node gets nothing.
- Fingerprint: the first 12 hex digits of the value's sha256. No command prints a value.

## 5. Push (one node)

A node gets P when: P is stored, the node's `khaos.creds` wants it, and the node is in
P's scope. For a running node:

1. Some providers: their `export VAR='value'` lines (and a header) on stdin to
   `docker exec -i -u <user> -w / <node> sh -c "$CRED_WRITE"`: `umask 077`, the home
   from `getent passwd $(id -u)`, `mkdir -p ~/.config/khaos`, write `.creds.env.new`,
   rename to `creds.env`. None: `rm -f` that file.
2. codex given: the key on stdin to `codex login --with-api-key` (`umask 077`), if the
   node has `codex`. Not given, but the record says it was: `codex logout`.
3. claude given: Claude Code's first-start questions answered in `~/.claude.json`, if
   the node has `node` (no secret: nothing on stdin): `hasCompletedOnboarding`, `theme`
   `dark` unless one is set, `projects["/workspace"].hasTrustDialogAccepted`; the rest
   of the file is kept, one that isn't a JSON object left alone. A failure is printed
   (`  <node>: claude's first-start settings … not written`); the node still counts as
   given. Taking claude away leaves the file as it is.
4. Write the record (or delete it), print `  <node>: <providers>` / `none` /
   `none (--creds none)`.

A stopped node: `  <node>: not running — skipped`, and the command exits non-zero (the
store change, if any, stays) and names the nodes that aren't up to date. A node whose
labels can't be read is skipped the same way (when every node is picked). `cred clear` also runs `codex logout` where the record
had codex.

## 6. The node manager's gate (`khaos gate`)

- `KHAOS_CRED_VALUE` never comes from the caller's environment; `KHAOS_CLIENT` is set.
- The host: every `cred` sub-command (`login-create` and `login-done` too).
- Remote: `cred set|remove` (with a provider), `list` (no arguments), `push`, `clear`;
  `--value-file` refused (resolved on the client); anything else denied.
- The audit line shows `--value <redacted>`; then `--value V` is taken off the
  arguments into `KHAOS_CRED_VALUE` (more than one `--value`: denied).
- The value reaches `khaos cred set` as the gate's secret, never as an argument; a
  `--value-file` reaching the node manager is refused.

## 7. Login container

- `cred login-create claude` (trust `host` only): needs `NODE_PROXY`; `NODE_IMAGE`
  must exist and not be the controller's or the manager's image. Removes an old login
  container (refused if a container with that name isn't labelled `khaos.node=login`).
  Warns if the proxy isn't running, or (allowlist) doesn't cover `claude.ai`,
  `platform.claude.com`, `api.anthropic.com`.
- `docker create -it --name khaos-cred-login --label khaos.node=login`, khaos network,
  CoreDNS, the proxy settings, `--user 1000:1000 -e HOME=/tmp -w /tmp --read-only
  --tmpfs /tmp --cap-drop ALL --security-opt no-new-privileges --pids-limit 256
  --entrypoint /usr/local/bin/claude`, command `setup-token`. No bind mounts.
- `cred login-done` (trust `host`): `docker rm -fv` (the image's anonymous volume too).
- The host side needs a terminal (stdin and stdout); runs `login-create`, sets an EXIT
  trap for `login-done`, attaches with `docker start -ai`, asks on `/dev/tty`, sends
  `cred set claude --value …` with the given scope, then `login-done`, then `--to`.

## 8. Docs, invariants

- `khaos` usage; [coding agents](../guides/coding-agents.md); CLAUDE.md invariant; this spec.
- `khaos-node` image: Codex (static binary) and Gemini (npm tarball, Debian Node.js),
  pinned by sha256 / sha512 integrity; `/etc/gemini-cli/settings.json` turns off
  Gemini's update checks; `/etc/profile.d/khaos-creds.sh`; the system gitconfig makes
  `gh auth git-credential` git's credential helper for `https://github.com` and
  `https://gist.github.com`. The controller and node
  manager images get none of it.

## 9. Tests

1. `node add --tag`: sorted, no duplicates; in `node info` (and `--machine`), `node list`.
2. Bad tags (case, `_`, leading/trailing `-`, empty parts, spaces, too long, 17 tags),
   `--tag` with `--no-tags`, `--no-tags` without `--replace`: refused, node unchanged.
3. `--replace` keeps tags; `--tag` replaces; `--no-tags` clears.
4. Tags from a remote caller (ctl).
5. `cred set claude`: store layout (0700/0600 root), value in the file; every node but
   the `--creds none` one has it in a login shell (file 0600, the user's), not in a
   non-login one; `--creds` sorted, default `all`, in `node info`.
6. The value isn't in `docker inspect` (nodes, manager), the audit log (redacted there),
   `cred list` or the command's output.
7. Scopes: `--tag`, `--nodes`, both; a node's `--creds` still counts; codex logged
   in where it's given (and nothing in `~/.codex` writable by others), not elsewhere;
   push keeps to the scopes; `cred list` scopes and per-node lines; `--nodes`: a whole
   name, globs (`t?`, `*c`), a list; bad characters (upper case, `_`, `(`, `[`,
   spaces), empty parts, too long, 33 entries, repeated `--nodes` or `--tag`, bad tag,
   `--applies-to`, unknown option: refused.
8. Setting again replaces the scope (out-of-scope nodes lose it).
9. Bad values per provider, unknown provider, empty value, unreadable file, no terminal:
   refused, store unchanged; `--value` on the command line is refused.
10. A stopped node: skipped, non-zero, marked `old`; keeps its file; a push updates it.
    An API key goes to `ANTHROPIC_API_KEY`, and the old variable goes.
11. `node add` pushes at once; `--replace` keeps `--creds`; `--creds none` removes the
    file; bad `--creds` refused.
12. `cred remove`: from the store and every node (codex logged out); refused when not
    stored, with options, for unknown providers.
13. `cred clear`: only the picked nodes; `cred list` shows `missing`; store unchanged.
14. Remote (ctl): set (with scope), list (`by` = ctl's address and key), push; the gate
    refuses `--value-file`, two `--value`s, `share`, `login-create`, missing provider,
    `list` with arguments; `khaos` in the node manager has no `cred`; `cred
    login` from ctl refused.
15. `node remove --purge` drops the node's record.
16. `cred login`: other providers, no terminal, `--to` this host or not digits,
    `--value`: refused; `login-create`/`login-done` refused remotely (and by
    `khaos` in the node manager); `share` refused remotely, without `--to`, to this host, when not stored or its scope can't be read; it sends the stored scope unless `--tag`/`--nodes` are given.
17. The login container's settings (user, entrypoint, command, read-only, capabilities,
    `no-new-privileges`, TTY, label, not privileged, only the khaos network, no binds,
    a 64 MB tmpfs `/tmp`, the working folder, the PID limit, the proxy; created, not
    started); `login-done` removes it; a foreign container with its name is left alone.
18. `cred login claude --nodes ta` on a terminal (`script`), with a stand-in
    `claude` as `khaos-node:latest`: it ran `setup-token` as UID 1000 with the proxy; the
    pasted token is stored (scope kept), pushed, not echoed; the container is gone.
19. `github`: `ghu_`, `ghs_`, `ghr_` and unprefixed values refused (store unchanged);
    stored as `GH_TOKEN`, pushed to the scope (a node's `--creds` still counts);
    `gh auth token` gives it, and so does `git credential fill` for `https://github.com`
    and `https://gist.github.com`, not for other hosts nor where the node lacks it;
    `cred list`; a `gho_` token replaces it (`--nodes ta,ta`: shown once).
20. A meta with `re=` (the old `--applies-to`): a push gives it to no node, `cred list`
    says to set it again; set again, it's back and `re=` is gone; `cred remove` takes
    it away from git too.
21. A value ending in `=` arrives whole, through `cred set` and `node add` (the same
    fingerprint in `cred list`, not `old`); without its meta, a push and `node add` give
    it to no node, and `cred list` says so.

`make demo` also checks that `codex` and `gemini` run in a node (not in `ctl` or the
node manager, nor Node.js), Gemini's update checks are off, and neither binary is
writable by the login user.

## 10. Non-goals

- Sharing browser (refreshing OAuth) logins between nodes.
- Revoking credentials with the providers.
- Giving credentials to the node's app process (only SSH login shells get them).
- A login container for copilot, codex or gemini (their tokens/keys are pasted).
