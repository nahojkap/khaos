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
