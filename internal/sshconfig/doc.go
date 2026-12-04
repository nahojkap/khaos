// Package sshconfig keeps a node's entry in a user's ~/.ssh/config (between marker lines)
// and its host key in their ~/.ssh/known_hosts: --ssh-config, on the client. The node's
// details come from its host's node manager ('node info --machine'); the files are the
// user's own, changed in place.
package sshconfig
