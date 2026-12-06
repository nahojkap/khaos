# The images, for `docker buildx bake` (CI; later the published images too). Same images
# and tags as `make images`, which stays the way to build them on a host (it also works
# with Docker 20's classic builder; this needs BuildKit).
#
# khaos-controller and khaos-nodemgr build FROM ${BASE_IMAGE} (khaos-base:latest): here
# that name is the `base` target, so they don't depend on a khaos-base already in Docker.
# The same for BIN_IMAGE (khaos-bin:latest) and the `bin` target.

# the version in the khaos binary and on the infrastructure images (khaos-node isn't one)
variable "VERSION" { default = "0.0.0-dev" }
# a release's registry (ghcr.io/OWNER), in the khaos that the node manager and the
# controller run: without it they'd take themselves for a development build (NODE_IMAGE
# khaos-node:latest, never pulled). No digests: an image can't hold its own.
variable "REGISTRY" { default = "" }

target "infra" {
  labels = { "org.opencontainers.image.version" = VERSION }
}

group "default" {
  targets = ["bin", "base", "node", "controller", "nodemgr", "proxy", "wg"]
}

target "bin" {
  inherits   = ["infra"]
  context    = "."
  dockerfile = "images/khaos-bin/Dockerfile"
  args       = { VERSION = VERSION, REGISTRY = REGISTRY }
  tags       = ["khaos-bin:latest"]
}

target "base" {
  inherits = ["infra"]
  context = "images/khaos-node"
  target  = "base"
  tags    = ["khaos-base:latest"]
}

target "node" {
  context = "images/khaos-node"
  tags    = ["khaos-node:latest"]
}

target "controller" {
  inherits = ["infra"]
  context    = "."
  dockerfile = "images/controller-node/Dockerfile"
  contexts   = { "khaos-base" = "target:base", "khaos-bin" = "target:bin" }   # the bare name: BuildKit matches no tag here
  tags       = ["khaos-controller:latest"]
}

target "nodemgr" {
  inherits = ["infra"]
  context    = "."
  dockerfile = "images/nodemgr/Dockerfile"
  contexts   = { "khaos-base" = "target:base", "khaos-bin" = "target:bin" }   # the bare name: BuildKit matches no tag here
  tags       = ["khaos-nodemgr:latest"]
}

target "proxy" {
  inherits = ["infra"]
  context = "images/edge-proxy"
  tags    = ["khaos-proxy:latest"]
}

target "wg" {
  inherits = ["infra"]
  context = "images/wg-tools"
  tags    = ["khaos-wg:latest"]
}
