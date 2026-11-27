# The images, for `docker buildx bake` (CI; later the published images too). Same images
# and tags as `make images`, which stays the way to build them on a host (it also works
# with Docker 20's classic builder; this needs BuildKit).
#
# khaos-controller and khaos-nodemgr build FROM ${BASE_IMAGE} (khaos-base:latest): here
# that name is the `base` target, so they don't depend on a khaos-base already in Docker.

group "default" {
  targets = ["base", "node", "controller", "nodemgr", "proxy", "wg"]
}

target "base" {
  context = "images/khaos-node"
  target  = "base"
  tags    = ["khaos-base:latest"]
}

target "node" {
  context = "images/khaos-node"
  tags    = ["khaos-node:latest"]
}

target "controller" {
  context    = "."
  dockerfile = "images/controller-node/Dockerfile"
  contexts   = { "khaos-base" = "target:base" }   # the bare name: BuildKit matches no tag here
  tags       = ["khaos-controller:latest"]
}

target "nodemgr" {
  context    = "."
  dockerfile = "images/nodemgr/Dockerfile"
  contexts   = { "khaos-base" = "target:base" }   # the bare name: BuildKit matches no tag here
  tags       = ["khaos-nodemgr:latest"]
}

target "proxy" {
  context = "images/edge-proxy"
  tags    = ["khaos-proxy:latest"]
}

target "wg" {
  context = "images/wg-tools"
  tags    = ["khaos-wg:latest"]
}
