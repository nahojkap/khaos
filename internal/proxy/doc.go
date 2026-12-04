// Package proxy is the proxy's allowed domains in the node manager: 'proxy domains
// list|add|remove', 'proxy state' (what other hosts read) and 'proxy sync', which
// 'khaos sync', the node manager's main process, runs every SYNC_INTERVAL seconds.
// 'proxy start|stop|logs' run the proxy itself (on the host, khaos-nodes.sh first writes
// its lines into khaos.conf and applies the firewall).
//
// Two lists, in $STATE_DIR/proxy (the proxy has the folder read-only at
// /etc/squid/allow):
//
//	domains.state    the global list, synced between hosts: per domain its latest
//	                 change, "domain<TAB>add|del<TAB>time<TAB>host" (time: 20 digits,
//	                 nanoseconds); merging keeps the newest (ties: the higher host),
//	                 so every host ends with the same list and deletions stick
//	local-domains    this host's own, never synced
//	allowed-domains  what the proxy reads: the global adds and the local entries,
//	                 without those a broader .domain covers
//	.lock            flock(2): every change and sync
//
// Invariants:
//   - Sync is pull-only, from the node manager, with the host's sync key; a sync key may
//     only run 'proxy state' (the gate's rule). The local list is never synced.
//   - What another host sends is checked line by line: a domain in its one form, a known
//     host, and no change dated more than 5 minutes ahead; anything else is left out.
//   - If the proxy rejects a new list, the files go back to what they were.
package proxy
