// Package manager is the host's node manager, from the host: 'manager start|stop|logs|
// status'. It runs where the host's root runs khaos, never in the node manager (which
// can't recreate itself, and whose gate refuses 'manager').
//
// 'manager start' (re)creates the container nodemgr, always at <CTRL_PREFIX>.<ID>.4 on the
// controller network, from NODE_MGR_IMAGE, which must be this khaos's version: every
// command the host sends it compares the two. Its mounts are fixed here, never given:
// the Docker socket, $STATE_DIR at the same path (bind-mount paths for node data are the
// same on the host and in the manager), khaos.conf read-only, its own host and login
// keys, the sync keys read-only, and MOUNT_ROOTS read-only at their own paths (checked
// here first: real folders, none protected). Labels record what it has: khaos.conf's
// path and MOUNT_ROOTS.
//
// 'manager status' reads Docker and $STATE_DIR only, so it works while the node manager
// is down.
package manager
