# ADR 0005: Agent credentials — log in once per host, copy into khaos nodes

- **Status:** Accepted; implemented 2026-11-23
- **Date:** 2026-11-23
- **Depends on:** ADR 0003 (one controller per host), ADR 0004 (labels as the record),
  the node manager as the only way to change nodes.
- **Spec:** [docs/specs/agent-credentials.md](../specs/agent-credentials.md)

## Context

khaos-node ships coding agent CLIs: Claude Code, GitHub Copilot CLI, and (from now on)
OpenAI Codex CLI and Gemini CLI. Until now each node signed in separately ("Logins
aren't shared between nodes": one compromised node would expose them all). With many
nodes, on several hosts, that means many browser sign-ins, and new nodes start without.

The ask: log in once on a host, keep the credentials in one place per host, and give
them to every running khaos node, also on the other hosts.

The constraints:

- Nodes change only through the node manager (`nodemgr-run`), the host's own too.
- OAuth logins that refresh themselves (Claude's `/login`, Codex's ChatGPT login,
  Copilot's device flow, Gemini's Google login) rotate their refresh tokens: copies of
  one login on many nodes and hosts invalidate each other the first time one refreshes.
- A khaos node is not trusted by other nodes. A shared, writable `~/.claude` would let
  one node plant hooks or settings (`settings.json` hooks run commands) in every other.
  (Amended by ADR 0010: except within a trust group, which a node joins only on
  request, and whose members must get the same credentials.)
- Secrets must not show up in `ps` (`/proc/*/cmdline` is readable by every user on the
  host, for container processes too), `docker inspect`, logs or the audit log.

## Decision

### Long-lived credentials only

| Provider | What is stored | In the node |
|---|---|---|
| `claude` | a `claude setup-token` token (`sk-ant-oat…`, about a year, subscription) or an API key (`sk-ant-api…`) | `CLAUDE_CODE_OAUTH_TOKEN` / `ANTHROPIC_API_KEY` |
| `copilot` | a fine-grained GitHub token (`github_pat_…`, "Copilot Requests" permission); classic `ghp_` tokens are refused (Copilot rejects them) | `COPILOT_GITHUB_TOKEN` |
| `codex` | an OpenAI API key | `OPENAI_API_KEY`, and `codex login --with-api-key` (Codex reads keys only from its own login) |
| `gemini` | a Gemini API key | `GEMINI_API_KEY` |

None of these refreshes, so any number of copies can coexist. Browser logins inside a
node still work as before; they stay per node.

### A store per host, copied — not mounted — into nodes

- The node manager keeps `$STATE_DIR/agents/` (0700 root): `<provider>` (`VAR=value`,
  0600), `<provider>.meta` (when, by whom, and its scope), and `nodes/<node>` (what each
  node was given, by fingerprint). Only the node manager writes it.
- A node gets the credentials as `~/.config/khaos/agents.env` (0600, the login user's),
  written by `docker exec -u <user> <node> sh -c <fixed script>` with the content on
  **stdin**. `/etc/profile.d/khaos-agents.sh` sources it in login shells, like the
  proxy settings. It works on running nodes, without a restart, and keeps working after
  `--replace` (the home is kept).
- Writing inside the node, as its user, means a symlink in the node's home can only
  ever point the write somewhere in the node, never at the host. The manager never
  writes into `$STATE_DIR/nodes/<node>/data/home` itself.
- No mount: a shared volume would make every node able to change every other node's
  agent settings, and would need a `--replace` (restart) of every running node.

### Which nodes get what

- A node's `khaos.agents` label: `all` (default), `none`, or a list of providers
  (`node add --agents`, kept on `--replace`).
- Each provider's **scope** in the store: `agent set P --tag T --applies-to REGEX`
  (tag: a node label `khaos.tags`, from the new `node add --tag`; REGEX: a full match of
  the node name). No options: every node. Setting it again replaces the scope; a push
  then takes it away from nodes out of the scope.
- A node has exactly what's stored, in scope and wanted by its label, after each push.
  `agent push|clear --tag/--applies-to` only pick which nodes are acted on now.
- `node add` (and `--replace`) pushes to the new node right away.

### Getting a credential in

- `agent set P`: the client asks for the value (hidden), or reads `--value-file FILE`
  (`-`: stdin); it travels as `--value V` in the NUL-separated arguments to the node
  manager (`docker exec` stdin, or SSH stdin with `-H`). `nodemgr-run` redacts it in
  the audit log and moves it into `KHAOS_AGENT_VALUE` before it runs `khaos-nodes.sh`, so
  it's never in an argv.
- `agent login claude` (host only): the node manager creates a throwaway container from
  `NODE_IMAGE` running `claude setup-token`, on khaos with the proxy like a node, but
  read-only, no mounts, no capabilities, `no-new-privileges`, UID 1000. The host's
  `khaos-nodes.sh` attaches your terminal (`docker start -ai`), then asks for the token
  the CLI showed, stores it and has the manager remove the container. The token is
  pasted rather than scraped from the terminal output, which wraps it.

### Other hosts

- `-H ID[,ID…] agent set|remove|list|push|clear` goes to those hosts' node managers,
  like other node commands; the value is asked for once.
- `agent login claude --to ID,…` and `agent share P --to ID,…` (host only) send the
  value on to other hosts' node managers (as `agent set` there), over the existing SSH
  path to `nodemgr@<CTRL_PREFIX>.<ID>.4`, with your SSH access to them.
- Sync keys (proxy domain sync) still may only run `proxy state`.

## Consequences

- **Trust widens, on purpose.** Everyone who may manage khaos nodes on a host (the host,
  and node-manager key holders — from any controller) can now get the stored
  credentials (add a node, or `--replace` one with their own command) and can set or
  replace them. Every node in scope holds them, so one compromised node exposes them:
  scope them (`--tag`, `--applies-to`, `--agents`), use keys with limits, and rotate
  them (`agent set` again, then revoke the old one with the provider).
- The README's "logins aren't shared" becomes: browser logins aren't; the stored ones are.
- Codex gets a login written by khaos (`codex login --with-api-key`); `codex logout`
  undoes it when codex is removed from the node (only if the record says khaos did it).
- Gemini asks once which auth method to use (it preselects the API key).
- Non-login `ssh node cmd` doesn't see the variables, like the proxy: `bash -lc`.
- A stopped node keeps its last file; `agent list` marks it (`old`, `missing`,
  `removed`) until a push.
- Removing a provider (`agent remove`) or a node from a scope deletes the file's line on
  the next push; it does not revoke anything with the provider.

## Not tested in the sandbox

- The real `claude setup-token` sign-in (browser, real account): tested with a
  stand-in `claude` that prints a token.
- Real tokens against the providers' APIs.
- `-H`, `--to` and `share` across real hosts (WireGuard): they use `remote_run`'s path,
  which is tested from `ctl` to the local node manager.
