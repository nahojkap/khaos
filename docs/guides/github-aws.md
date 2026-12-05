# GitHub CLI and AWS CLI

The GitHub CLI and the AWS CLI in khaos nodes.

`khaos-node` also comes with the [GitHub CLI](https://cli.github.com/) (`gh`, with
Debian's `git`) and the [AWS CLI v2](https://docs.aws.amazon.com/cli/) (`aws`), pinned
in `images/khaos-node/Dockerfile` like the agent CLIs; controllers and the node manager
don't have them. They can't update themselves (root-owned) and gh's update notices are
off: to update, use a newer `khaos-node` (its pins are bumped weekly; [updating](custom-images.md#updating)). Their settings and sign-ins
live in the login user's home (`~/.config/gh`, `~/.aws`), kept on the host like the
agents' (see [Managing nodes](nodes.md#managing-nodes)). The node has no keychain, so
`gh auth login` stores its token in plain text in `~/.config/gh/hosts.yml`.

Both use the edge proxy (`HTTPS_PROXY`, in SSH sessions). Allow what you use:

```bash
# on a host; from a controller, or a client with -H ID: without sudo
# gh and git over HTTPS: API, sign-in (device flow), clones, release downloads
sudo khaos proxy domains add github.com api.github.com codeload.github.com \
  objects.githubusercontent.com
# aws: every service endpoint, and IAM Identity Center sign-in (aws sso login)
sudo khaos proxy domains add .amazonaws.com
```

`aws sso login` and `gh auth login` print a URL to open in a browser on your own
machine. `git` over SSH (`git@github.com:…`) doesn't go through the proxy, so it
doesn't work from a khaos node: use HTTPS, which git does with gh's token (the image
sets gh as git's credential helper for github.com). Rather than `gh auth login` on
every node, store a token once per host: `cred set github` ([credentials](coding-agents.md#credentials-log-in-once-per-host)).
