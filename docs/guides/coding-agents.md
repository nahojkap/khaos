# Coding agents: Claude Code, Copilot, Codex, Gemini

Coding agents in khaos nodes (Claude Code, Copilot, Codex, Gemini), and their credentials.

`khaos-node` comes with [Claude Code](https://code.claude.com/docs) (`claude`),
[GitHub Copilot CLI](https://github.com/github/copilot-cli) (`copilot`),
[OpenAI Codex CLI](https://github.com/openai/codex) (`codex`) and
[Gemini CLI](https://github.com/google-gemini/gemini-cli) (`gemini`, run by Debian's
Node.js), pinned in `images/khaos-node/Dockerfile`. Controllers and the node manager
don't have them. Their self-updates are off, and they can't replace themselves anyway
(root-owned): to update, use a newer `khaos-node` (its pins are bumped weekly;
[updating](custom-images.md#updating)). Each keeps its settings
in the login user's home (`~/.claude` and `~/.claude.json`, `~/.copilot`, `~/.codex`,
`~/.gemini`), which is kept on the host (see [Managing nodes](nodes.md#managing-nodes)): it
survives `--replace` and image updates. Only `node remove --purge` deletes it.

Sign in either per node, in a browser (below), or once per host, with long-lived
tokens and API keys the node manager hands out to the nodes
([Credentials](#credentials-log-in-once-per-host)).

- **Start them in `/workspace`** (interactive sessions start there) or a repository
  inside it. They remember which folders you trust: say yes once for `/workspace` and
  once for each repository you clone into it. Claude Code never remembers trust for the
  home folder itself, so it would ask every time there.
- **Copilot asks whether to store its token in plain text**: the node has no keychain,
  so answer yes, or it asks you to sign in again in every session. The token ends up in
  `~/.copilot/config.json`, on the host in the node's root-only `data/` folder.
- **`ssh node 'claude -p …'`** starts in the home folder, in a non-login shell (no
  proxy, no stored credentials): use `ssh node 'bash -lc "cd /workspace && claude -p …"'`.
- **hc** (herdr-core): its server starts with the node, as the login user, in
  `/workspace`, with a login shell's environment (the proxy, the credentials the node
  has then). herdr-app and other machines (`hc machine add`, over SSH) attach to it, so
  terminals keep running when they disconnect. A new terminal with no command is a
  login shell, like an SSH session (`/workspace`, the proxy, the current credentials),
  set in `~/.config/herdr-core/config.toml`, which a node writes when there is none (it
  never changes yours: add `shell = ["env", "-u", "KHAOS_IN_WORKSPACE", "bash", "-l"]`
  to it). `hc run CMD` and `hc exec CMD` run `sh -c CMD` with the server's environment,
  in the caller's folder (`hc` on the node) or `/workspace` (herdr-app); credentials
  pushed later reach them only after a node restart or `hc server restart` in an SSH
  session (the new server takes that session's environment and folder; terminals keep
  running), or use `hc run 'bash -lc CMD'`.
  Nodes in one [trust group](trust-groups.md#trust-groups-nodes-that-drive-each-others-terminals)
  are each other's hc machines.
- Browser sign-ins aren't shared between nodes: one compromised node would expose them all.

Like everything in khaos, they reach the internet only through the edge proxy
(`HTTPS_PROXY` is set in SSH sessions; all four use it). Allow their domains once,
for all hosts:

```bash
# on a host; from a controller, or a client with -H ID: without sudo
# Claude Code: API, sign-in (claude.ai or Console account)
sudo khaos proxy domains add api.anthropic.com claude.ai platform.claude.com
# Copilot CLI: sign-in (device flow), API
sudo khaos proxy domains add github.com api.github.com .githubcopilot.com \
  copilot-proxy.githubusercontent.com origin-tracker.githubusercontent.com
# Codex CLI: API (and auth.openai.com chatgpt.com for a ChatGPT sign-in)
sudo khaos proxy domains add api.openai.com
# Gemini CLI: API (and oauth2.googleapis.com accounts.google.com
# cloudcode-pa.googleapis.com for a Google sign-in)
sudo khaos proxy domains add generativelanguage.googleapis.com
```

Sign in from an SSH session (`claude`; `copilot` then `/login`; `codex`; `gemini`): each
prints a URL to open in a browser on your own machine, which doesn't need the proxy.

Not in the list above, add them if you want what they're for: for Claude Code,
`http-intake.logs.us5.datadoghq.com` (telemetry; off with `DISABLE_TELEMETRY=1`),
`raw.githubusercontent.com` (`/release-notes`), `mcp-proxy.anthropic.com` (claude.ai
connectors), `registry.npmjs.org` and `github.com` (plugins); for Copilot,
`collector.github.com`, `copilot-telemetry.githubusercontent.com` and
`default.exp-tas.com` (telemetry, experiments). The lists come from
[Claude Code's network requirements](https://code.claude.com/docs/en/network-config#network-access-requirements)
and [GitHub's Copilot allowlist](https://docs.github.com/en/copilot/reference/copilot-allowlist-reference);
the Codex and Gemini lists are the API hosts only. If something is still refused,
`khaos proxy logs` shows what was asked for.

## Credentials: log in once per host

Instead of signing in on every node, store long-lived credentials once per host; the
node manager writes them into the khaos nodes:

| Provider | What to store | The node gets |
|---|---|---|
| `claude` | a token from `claude setup-token` (Claude subscription, about a year) or an API key | `CLAUDE_CODE_OAUTH_TOKEN` / `ANTHROPIC_API_KEY`, and Claude Code's first-start questions answered in `~/.claude.json`: onboarding done, the dark theme (unless it has one), `/workspace` trusted |
| `copilot` | a fine-grained GitHub token with the "Copilot Requests" permission (classic `ghp_` tokens don't work) | `COPILOT_GITHUB_TOKEN` |
| `codex` | an OpenAI API key | `OPENAI_API_KEY`, and a `codex login --with-api-key` |
| `gemini` | a Gemini API key | `GEMINI_API_KEY` (Gemini asks once to use it) |
| `github` | a GitHub personal access token (fine-grained `github_pat_…` or classic `ghp_…`) or `gh auth token`'s `gho_…`; short-lived app tokens (`ghu_`, `ghs_`) are refused | `GH_TOKEN`, for `gh` and `git` over HTTPS |

```bash
sudo khaos cred login claude            # a throwaway container runs 'claude setup-token':
                                        # sign in at its URL, paste the browser's code (CODE#STATE)
                                        # into claude, then give khaos the token it prints (sk-ant-oat01-…)
sudo khaos cred set copilot             # asks for the token (hidden)
sudo khaos cred set codex --value-file key.txt --tag ai   # only nodes tagged ai
sudo khaos cred set gemini --nodes 'dev-*,ci'           # nodes named dev-... and ci
sudo khaos cred set github --tag ci     # gh and git push on nodes tagged ci
sudo khaos cred list                    # fingerprints, scopes, what each node has
sudo khaos cred push                    # bring nodes up to date (e.g. after a restart)
sudo khaos cred remove codex            # from the store and every node
khaos -H 2,3 cred set claude                 # from a controller: asked once, set on hosts 2 and 3
sudo khaos cred share claude --to 2,3   # this host's stored value and scope to hosts 2 and 3
sudo khaos cred login claude --to 2,3   # ...or right after signing in
```

- **Where they live:** on the host, root-only in `$STATE_DIR/creds`; in a node, in
  `~/.config/khaos/creds.env` (0600), read by login shells (SSH sessions, `bash -lc`, new hc terminals),
  not by the node's app. Pushing works on running nodes, without a restart; a new node
  (`node add`, `--replace`) gets them right away. A stopped node keeps its last copy;
  `cred list` shows it as `old` or `missing` until `cred push`.
- **Which nodes:** a provider's scope is set with it (`--tag T`; `--nodes LIST`, node
  names or globs, comma-separated — `web,dev-*`, `*` any characters, `?` one; both: both
  must match; none: every node) and kept until it's set again. `cred list` shows each
  provider's scope, and `cred set` prints which nodes got it. A node can opt out or limit itself: `node add --creds none` or
  `--creds claude,codex` (kept on `--replace`). Tags: `node add --tag ai,web`.
  `cred push|clear --tag/--nodes` only pick the nodes acted on now.
- **Never shown:** values aren't printed, logged (the audit log says `<redacted>`), put
  in a command line or in a container's environment; `cred list` shows fingerprints.
- **Trust:** everyone who may manage khaos nodes on a host (the host, node-manager key
  holders) can get and replace these, and every node in scope holds them (and every
  node of its [trust group](trust-groups.md#trust-groups-nodes-that-drive-each-others-terminals) can read them). Scope them,
  use keys with limits, rotate them (`cred set` again, then revoke the old one with the
  provider: `cred remove` doesn't).
- **`cred login`** needs the proxy and its Claude domains (it warns otherwise); the
  container is khaos-node's `claude`, read-only, without mounts or capabilities.
