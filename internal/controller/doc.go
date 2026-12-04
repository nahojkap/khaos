// Package controller is the host's one controller, ctl at <CTRL_PREFIX>.<ID>.3: 'controller
// start|stop' in the node manager (from its gate, the host caller only) and 'controller
// status' on the host.
//
// The host's khaos-nodes.sh reads CONTROLLER_* from khaos.conf and passes every setting
// explicitly, so the node manager never depends on its (possibly stale) copy of the file;
// the settings are checked here again (Check), and status checks khaos.conf's as they
// are now.
//
// Invariants kept here:
//   - Exactly one controller per host: start refuses while anything but ctl, the node
//     manager and CoreDNS is on the controller network, and a container named ctl that
//     isn't the controller is never touched.
//   - Khaos is never advertised on Tailscale: CONTROLLER_TS_ROUTES are controller subnets
//     only.
//   - A host with WireGuard peers has ctl as its Tailscale gateway.
//   - Never mounts on ctl but its own keys, its Tailscale state and the auth key file.
//   - The Tailscale auth key is never in an argv or the container's environment: the gate
//     takes it off --ts-authkey, and it's written root-only and mounted read-only.
package controller
