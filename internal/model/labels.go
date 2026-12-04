package model

// The labels on khaos's containers. They're the only record of a node's mounts and of its
// trust group.
const (
	LabelNode       = "khaos.node" // one of the Kind constants
	LabelTrustGroup = "khaos.trust-group"
	LabelVolumes    = "khaos.volumes"
	LabelMounts     = "khaos.mounts"
	LabelTmpfs      = "khaos.tmpfs"
	LabelWorkspace  = "khaos.workspace"
	LabelSSHUser    = "khaos.ssh-user"
	LabelTags       = "khaos.tags"  // comma-separated, sorted
	LabelCreds      = "khaos.creds" // #nosec G101 -- a label's name; which credentials it takes: all, none, or providers
	LabelDNS        = "khaos.dns"   // a node's DNS aliases, comma-separated
	LabelTailscale  = "khaos.tailscale"
	LabelMountRoots = "khaos.mount-roots" // the node manager's: MOUNT_ROOTS it has, comma-separated
	LabelConf       = "khaos.conf"        // the node manager's: khaos.conf's path on the host
	LabelCtlConfig  = "khaos.ctl-config"  // the controller's: a hash of what it was made from
)

// The values of LabelNode.
const (
	KindKhaos      = "khaos"
	KindController = "controller"
	KindManager    = "manager"
	KindProxy      = "proxy"
	KindLogin      = "login"
)

// LabelImageVersion is the khaos version an infrastructure image belongs to.
const LabelImageVersion = "org.opencontainers.image.version"

// LabelNodeInterface is a node image's node interface: the version of what khaos relies on
// inside a node (the entrypoint, sshd and /etc/ssh/trust/%u, creds.env, hc, /workspace).
// khaos-base sets it; images built FROM khaos-node or khaos-base inherit it; the
// controller's and node manager's images clear it.
const LabelNodeInterface = "khaos.node-interface"

// NodeInterfaces are the node interfaces this khaos runs: 'node add' refuses an image
// with another, or none.
var NodeInterfaces = []string{"1"}
