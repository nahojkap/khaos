# Dev tasks. Meant for the dev container (.devcontainer/), where Docker is
# Docker-in-Docker — `up`, `test`, `demo` change networking inside that sandbox only.

CONF ?= $(CURDIR)/.devcontainer/khaos.dev.conf
export CONF
SUDO  = sudo env CONF=$(CONF)
STATE := $(shell bash -c '. "$$1" && echo "$$STATE_DIR"' _ $(CONF))
# the invoking user's key, also under sudo
KEY  ?= $(shell getent passwd "$${SUDO_USER:-$$(id -un)}" | cut -d: -f6)/.ssh/id_ed25519

SCRIPTS     = khaos-setup.sh install.sh images/khaos-node/entrypoint.sh images/khaos-node/workspace.sh images/khaos-node/khaos-creds.sh \
              images/controller-node/ts-entrypoint.sh images/controller-node/ts-nat.sh images/edge-proxy/entrypoint.sh \
              .devcontainer/post-create.sh .devcontainer/docker-nft.sh tests/docker-nft.sh tests/lib.sh tests/volumes.sh tests/creds.sh tests/ts-authkey.sh tests/gateway.sh tests/wg-relay.sh tests/status.sh tests/ts-lan.sh tests/trust.sh tests/help.sh tests/pins.sh tests/install.sh \
              images/khaos-node/khaos-hc-peers.sh images/khaos-node/pins.sh
DOCKERFILES = images/khaos-bin/Dockerfile images/khaos-node/Dockerfile images/controller-node/Dockerfile images/nodemgr/Dockerfile images/edge-proxy/Dockerfile images/wg-tools/Dockerfile

HADOLINT   = hadolint/hadolint:v2.15.1
ACTIONLINT = rhysd/actionlint:1.7.12
# what demo-core and suite build first; CI loads the images itself (IMAGES=)
IMAGES ?= images
# tests/<suite>.sh, each runnable on its own (make suite SUITE=…); make demo runs them all
SUITES = volumes creds ts-authkey gateway wg-relay status ts-lan trust proxy nodes help

# make suite: SUITE checked before anything is brought up or built
ifneq ($(filter suite,$(MAKECMDGOALS)),)
ifneq ($(words $(SUITE)) $(filter $(SUITE),$(SUITES)),1 $(SUITE))
$(error usage: make suite SUITE=<one of: $(SUITES)>)
endif
endif

.PHONY: help lint go-lint unit bin images hostbin up test demo demo-core suite down clean docs

help:
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-10s %s\n", $$1, $$2}'

lint: go-lint ## golangci-lint, shellcheck, hadolint, actionlint; the dev container's Docker setup (stubs); CI in step with the Makefile; no names from before one controller per host
	@echo "no stale controller names"
	! grep -nE 'node add [^`|]*--(controller|tailscale|publish)|remote[- ]controller' README.md khaos.conf.example \
	  docs/architecture/*.md docs/guides/*.md docs/reference/*.md docs/development.md \
	  images/*/*.yaml images/*/Dockerfile images/*/*.sh
	! grep -nE 'CTRL_INTERNET|PUBLISHED_TO_CTRL|NODE_CTRL_IMAGE' khaos-setup.sh khaos.conf.example \
	  .devcontainer/khaos.dev.conf images/*/*.yaml images/*/*.sh
	shellcheck -x $(SCRIPTS)
	tests/docker-nft.sh
	@echo "docker-bake.hcl (CI) builds what make images builds"
	[ "$$(grep -E '^ *tags *=' docker-bake.hcl | grep -o '"khaos-[a-z]*:latest"' | tr -d '"' | sort | tr '\n' ' ')" = \
	  "$$(sed -n '/^images:/,/^$$/p' Makefile | grep -o -- '-t khaos-[a-z]*' | sed 's/^-t //; s/$$/:latest/' | sort | tr '\n' ' ')" ]
	@echo "CI's demo matrix: core and every suite but help (which runs in lint)"
	[ "$$(sed -n 's/^ *suite: \[\(.*\)\]$$/\1/p' .github/workflows/ci.yml | tr -d ' ' | tr ',' '\n' | sort | tr '\n' ' ')" = \
	  "$$(printf '%s\n' core $(filter-out help,$(SUITES)) | sort | tr '\n' ' ')" ]
	@echo "the minisign secrets: only in release.yml, whose tag runs are in the release environment"
	[ "$$(grep -rl 'MINISIGN_SECRET_KEY\|MINISIGN_PASSWORD' .github)" = .github/workflows/release.yml ]
	[ "$$(grep -c '^ *environment:' .github/workflows/release.yml)" = 1 ]
	grep -qxF "    environment: \$${{ github.event_name == 'push' && 'release' || '' }}" .github/workflows/release.yml
	@echo "actionlint .github/workflows"
	docker run --rm -v "$(CURDIR):/repo:ro" -w /repo $(ACTIONLINT) -color
	@for f in $(DOCKERFILES); do echo "hadolint $$f"; \
	  docker run --rm -i -v "$(CURDIR)/.hadolint.yaml:/.hadolint.yaml:ro" $(HADOLINT) \
	    hadolint --config /.hadolint.yaml - < $$f || exit 1; done

# the version of this build: in the binary and on every infrastructure image (not on
# khaos-node, which has its own releases). The host's khaos refuses a node
# manager of another, so a development build's has what isn't committed too: a hash of it.
DEV_VERSION := $(shell c=$$(git rev-parse --short HEAD 2>/dev/null || echo unknown); \
  if [ -n "$$(git status --porcelain 2>/dev/null)" ]; then \
    c=$$c.dirty.$$({ git diff HEAD; git ls-files -oz --exclude-standard | xargs -0r cat; } 2>/dev/null | sha256sum | cut -c1-12); fi; \
  echo "$$c")
VERSION ?= 0.0.0-dev+$(DEV_VERSION)
INFRA    = --label org.opencontainers.image.version=$(VERSION)

images: ## build khaos-bin, khaos-base, khaos-node, khaos-controller, khaos-nodemgr, khaos-proxy and khaos-wg
	docker build $(INFRA) -f images/khaos-bin/Dockerfile --build-arg VERSION=$(VERSION) -t khaos-bin .
	docker build $(INFRA) --target base -t khaos-base images/khaos-node/
	docker build -t khaos-node images/khaos-node/
	docker build $(INFRA) -f images/controller-node/Dockerfile -t khaos-controller .
	docker build $(INFRA) -f images/nodemgr/Dockerfile -t khaos-nodemgr .
	docker build $(INFRA) -t khaos-proxy images/edge-proxy/
	docker build $(INFRA) -t khaos-wg images/wg-tools/
	@$(MAKE) --no-print-directory hostbin

hostbin: ## bin/khaos for this host: the node manager's own, from the khaos-bin image
	mkdir -p bin
	id=$$(docker create khaos-bin) && { docker cp -q "$$id:/khaos" bin/khaos; rc=$$?; docker container rm "$$id" >/dev/null; exit $$rc; }
	chmod 755 bin/khaos

# for another platform: make bin GOOS=darwin GOARCH=arm64
GOOS   ?= linux
GOARCH ?=
bin: ## build the khaos binary into bin/ (in Docker, no Go needed)
	docker build -f images/khaos-bin/Dockerfile --target build --build-arg VERSION=$(VERSION) \
	  --build-arg GOOS=$(GOOS) --build-arg GOARCH=$(GOARCH) -t khaos-bin-build .
	mkdir -p bin
	docker run --rm khaos-bin-build cat /khaos >bin/khaos
	chmod 755 bin/khaos

# Go's tools, in the image khaos is built with. The caches are a volume; the source is
# read-only.
GO_IMAGE    := $(shell sed -n 's/^ARG GO_IMAGE=//p' images/khaos-bin/Dockerfile)
GO_LINT     := golangci/golangci-lint:v2.15.0
GO_CACHE     = -v khaos-go-cache:/cache -e GOCACHE=/cache/build -e GOMODCACHE=/cache/mod -e GOLANGCI_LINT_CACHE=/cache/lint
GO_RUN       = docker run --rm $(GO_CACHE) -v "$(CURDIR):/src:ro" -w /src -e GOFLAGS=-buildvcs=false

go-lint: ## golangci-lint; go.mod and go.sum tidy; khaos builds for every platform a release has
	$(GO_RUN) $(GO_LINT) golangci-lint run ./...
	$(GO_RUN) $(GO_IMAGE) go mod tidy -diff
	for p in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64; do \
	  $(GO_RUN) -e CGO_ENABLED=0 -e GOOS=$${p%/*} -e GOARCH=$${p#*/} $(GO_IMAGE) go build -o /dev/null ./cmd/khaos || exit 1; done
	@echo "the docs: the command reference current (make docs), links resolve, every page reachable from the README"
	$(GO_RUN) $(GO_IMAGE) go test -count=1 -run 'TestDocs|TestAnchor' ./internal/cli

docs: ## docs/reference/commands.md, from the command table (make lint checks it's current)
	$(GO_RUN) $(GO_IMAGE) go run ./cmd/khaos help --markdown >docs/reference/commands.md

unit: ## Go's unit tests; the docker package's also against this Docker, with a container of their own
	$(GO_RUN) $(GO_IMAGE) go test -race ./...
	docker run --rm -d --init --name khaos-unit --label khaos.test=1 --network none $(GO_IMAGE) sleep 120 >/dev/null
	docker run -d --init --name khaos-unit-rm --label khaos.test=2 --network none $(GO_IMAGE) sleep 120 >/dev/null
	$(GO_RUN) -v /var/run/docker.sock:/var/run/docker.sock -e KHAOS_TEST_CONTAINER=khaos-unit \
	  -e KHAOS_TEST_IMAGE=$(GO_IMAGE) -e KHAOS_TEST_REMOVE=khaos-unit-rm \
	  $(GO_IMAGE) go test -count=1 -run TestRealEngine ./internal/docker; rc=$$?; \
	  docker stop khaos-unit >/dev/null; docker rm -f khaos-unit-rm khaos-unit-run khaos-unit-bad khaos-unit-new khaos-unit-gw khaos-unit-tty >/dev/null 2>&1; exit $$rc

up: ## create edge/khaos/controller networks, rules and CoreDNS (sandbox)
	$(SUDO) ./khaos-setup.sh up

test: up ## run khaos-setup.sh's isolation/DNS tests
	$(SUDO) ./khaos-setup.sh test

demo: demo-core ## everything: demo-core, then every suite in tests/ (SUITES)
	@for s in $(SUITES); do printf '\n=== tests/%s.sh\n' "$$s"; KEY=$(KEY) tests/$$s.sh || exit 1; done

demo-core: up $(IMAGES) hostbin ## node manager, controller, a khaos node through them, jumps, proxy, teardown
	sudo install -d -m 755 /srv/khaos-test   # MOUNT_ROOTS in the dev conf
	$(SUDO) ./bin/khaos manager start --key-file $(KEY).pub
	@echo "--- the node manager is always at .4 (no --ip)"
	$(SUDO) ./bin/khaos manager start --ip 10.21.1.9 2>&1 | grep -q "unknown option '--ip'"
	[ "$$(docker inspect -f '{{(index .NetworkSettings.Networks "khaos-controller").IPAddress}}' nodemgr)" = 10.21.1.4 ]
	@echo "--- the khaos binary: in the manager and controller images, its version their label's; no khaos-nodes.sh anywhere"
	for i in khaos-nodemgr khaos-controller; do \
	  v=$$(docker run --rm --network none --entrypoint khaos $$i version) && [ -n "$$v" ] && \
	  [ "$$v" = "khaos $$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.version"}}' $$i)" ] \
	    || { echo "$$i: $$v"; exit 1; }; done
	! docker exec nodemgr test -e /opt/khaos/khaos-nodes.sh
	! docker run --rm --network none --entrypoint sh khaos-controller -c 'command -v khaos-nodes || test -e /opt/khaos/khaos-nodes.sh'
	docker exec nodemgr khaos bogus 2>&1 | grep -qx "khaos: unknown command 'bogus' (see khaos help)"
	docker exec nodemgr khaos node list 2>&1 | grep -q "node list: comes to the node manager through its gate"
	[ -z "$$(docker image inspect -f '{{index .Config.Labels "org.opencontainers.image.version"}}' khaos-node)" ]   # its own releases
	@echo "--- the node interface: on khaos-base and khaos-node, not on the controller or node manager; each tool's version as pinned"
	for i in khaos-base khaos-node; do [ "$$(docker image inspect -f '{{index .Config.Labels "khaos.node-interface"}}' $$i)" = 1 ] || exit 1; done
	for i in khaos-controller khaos-nodemgr; do [ -z "$$(docker image inspect -f '{{index .Config.Labels "khaos.node-interface"}}{{index .Config.Labels "khaos.tool.hc"}}' $$i)" ] || exit 1; done
	for t in hc:HC claude:CLAUDE copilot:COPILOT codex:CODEX gemini:GEMINI gh:GH aws:AWSCLI; do \
	  v=$$(sed -n "s/^ARG $${t#*:}_VERSION=//p" images/khaos-node/Dockerfile); \
	  [ -n "$$v" ] && [ "$$(docker image inspect -f "{{index .Config.Labels \"khaos.tool.$${t%%:*}\"}}" khaos-node)" = "$$v" ] \
	    || { echo "khaos.tool.$${t%%:*}: not $$v"; exit 1; }; done
	! docker run --rm --network none --entrypoint sh khaos-node -c 'command -v khaos'
	@echo "--- the gate: nodemgr may run 'khaos gate' as root, with no other arguments; nodemgr-run is gone"
	! docker exec nodemgr test -e /usr/local/bin/nodemgr-run
	! docker exec -u nodemgr nodemgr sudo -n /usr/local/bin/khaos version
	! docker exec -u nodemgr nodemgr sudo -n /usr/local/bin/khaos gate node
	v=$$(./bin/khaos version | cut -d' ' -f2); \
	  a=$$(printf '%s\0' --khaos-version "$$v" node list | docker exec -i -u nodemgr -e 'SSH_CLIENT=10.21.1.3 5555 22' nodemgr sudo -n /usr/local/bin/khaos gate) && \
	  b=$$(printf '%s\0' --khaos-version "$$v" node list | docker exec -i -e KHAOS_CALLER=host:root nodemgr /usr/local/bin/khaos gate) && \
	  [ -n "$$a" ] && [ "$$a" = "$$b" ]
	printf '%s\0' --khaos-version "$$(./bin/khaos version | cut -d' ' -f2)" manager stop | docker exec -i -u nodemgr -e 'SSH_CLIENT=10.21.1.3 5555 22' -e KHAOS_CALLER=host:root nodemgr \
	  sudo -n /usr/local/bin/khaos gate 2>&1 | grep -qx "khaos: 'manager' is not allowed (.*)"
	@echo "--- the gate: a caller states its khaos version first; another X.Y, or none, is refused"
	printf 'node\0list\0' | docker exec -i -e KHAOS_CALLER=host:root nodemgr /usr/local/bin/khaos gate 2>&1 \
	  | grep -q "the caller didn't say its khaos version"
	printf '%s\0' --khaos-version 99.1.0 node list | docker exec -i -e KHAOS_CALLER=host:root nodemgr /usr/local/bin/khaos gate 2>&1 \
	  | grep -q "khaos 99.1.0 can't use this node manager's khaos .*: they must be the same X.Y"
	@echo "--- the controller: none before 'controller start', then exactly one, ctl at .3"
	[ -z "$$(docker ps -aq --filter label=khaos.node=controller)" ]
	@echo "--- refused: a khaos node before the controller exists (never khaos without its controller)"
	$(SUDO) ./bin/khaos node add early --key-file $(KEY).pub 2>&1 | grep -q 'no controller yet .* controller start'
	! docker container inspect early >/dev/null 2>&1
	$(SUDO) ./bin/khaos node list 2>&1 | grep -q 'this host has no controller'
	$(SUDO) ./bin/khaos controller start --key-file $(KEY).pub
	[ "$$(docker ps -a --filter label=khaos.node=controller --format '{{.Names}}')" = ctl ]
	[ "$$(docker inspect -f '{{(index .NetworkSettings.Networks "khaos-controller").IPAddress}} {{.HostConfig.RestartPolicy.Name}}' ctl)" = "10.21.1.3 always" ]
	@echo "--- apply again: nothing to change; --replace: recreated, same host key"
	id=$$(docker inspect -f '{{.Id}}' ctl); \
	  $(SUDO) ./bin/khaos controller start 2>&1 | grep -q 'ctl is up to date' && \
	  [ "$$(docker inspect -f '{{.Id}}' ctl)" = "$$id" ]
	fp=$$(sudo ssh-keygen -lf $(STATE)/nodes/ctl/hostkeys/ssh_host_ed25519_key.pub); id=$$(docker inspect -f '{{.Id}}' ctl); \
	  $(SUDO) ./bin/khaos controller start --replace && \
	  [ "$$(docker inspect -f '{{.Id}}' ctl)" != "$$id" ] && \
	  [ "$$(sudo ssh-keygen -lf $(STATE)/nodes/ctl/hostkeys/ssh_host_ed25519_key.pub)" = "$$fp" ]
	@echo "--- refused: the removed options, settings on the command line, node add/remove of ctl"
	$(SUDO) ./bin/khaos node add x --controller --key-file $(KEY).pub 2>&1 | grep -q "unknown option '--controller'"
	$(SUDO) ./bin/khaos node add x --tailscale --key-file $(KEY).pub 2>&1 | grep -q "unknown option '--tailscale'"
	$(SUDO) ./bin/khaos node add x --publish 2222:22 --key-file $(KEY).pub 2>&1 | grep -q "unknown option '--publish'"
	$(SUDO) ./bin/khaos controller start --user root 2>&1 | grep -q "unknown option '--user'"
	! docker container inspect x >/dev/null 2>&1
	$(SUDO) ./bin/khaos node remove ctl 2>&1 | grep -q "controller is changed with 'khaos controller"
	docker container inspect ctl >/dev/null
	@echo "--- refused: anything else on the controller network"
	docker run -d --name khaos-stray --network khaos-controller alpine:3 sleep 120 >/dev/null
	out=$$($(SUDO) ./bin/khaos controller start --replace 2>&1); rc=$$?; docker container rm -f khaos-stray >/dev/null; \
	  echo "$$out"; [ $$rc != 0 ] && echo "$$out" | grep -q 'other containers on the controller network: khaos-stray'
	@echo "--- published SSH (CONTROLLER_PUBLISH=2222): from another Docker network, through the host's port"
	t=$$(mktemp); { cat $(CONF); echo 'CONTROLLER_PUBLISH=2222'; } >$$t; \
	  sudo env CONF=$$t ./bin/khaos controller start; rc=$$?; rm -f $$t; [ $$rc = 0 ]
	docker port ctl 22/tcp | grep -q ':2222$$'
	gw=$$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}'); \
	  docker run --rm --network bridge alpine:3 nc -z -w3 $$gw 2222
	@echo "--- Tailscale gateway mode (CONTROLLER_TAILSCALE=1, through the proxy): ctl's settings; not logged in"
	if [ -c /dev/net/tun ]; then \
	  t=$$(mktemp); { cat $(CONF); echo 'CONTROLLER_TAILSCALE=1'; } >$$t; \
	  sudo env CONF=$$t ./bin/khaos controller start; rc=$$?; rm -f $$t; [ $$rc = 0 ] && \
	  [ "$$(docker inspect -f '{{index .Config.Labels "khaos.tailscale"}}' ctl)" = 1 ] && \
	  docker inspect -f '{{.HostConfig.CapAdd}}' ctl | grep -q NET_ADMIN && \
	  docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' ctl | grep -qx TS_MODE=gateway && \
	  docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' ctl | grep -qx 'HTTPS_PROXY=http://10.20.0.10:3128' && \
	  docker inspect -f '{{range .Config.Env}}{{println .}}{{end}}' ctl | grep -qx 'KHAOS_WG_PORT=51820' && \
	  timeout 15 sh -c 'until docker exec ctl iptables -t nat -S KHAOS-TS-PRE 2>/dev/null | grep -q -- "--to-destination 10.21.1.1:51820"; do sleep 0.5; done' && \
	  timeout 15 sh -c 'until docker exec ctl ps -eo args | grep -q -- "tailscale .* up .*--snat-subnet-routes=false"; do sleep 0.5; done'; \
	else echo "    (no /dev/net/tun here: skipped)"; fi
	@echo "--- CONTROLLER_INTERNET=1: the firewall is re-applied; ctl gets out, the node manager doesn't"
	t=$$(mktemp); { cat $(CONF); echo 'CONTROLLER_INTERNET=1'; } >$$t; \
	  out=$$(sudo env CONF=$$t ./bin/khaos controller start 2>&1); rc=$$?; rm -f $$t; echo "$$out"; \
	  [ $$rc = 0 ] && echo "$$out" | grep -q "isn't set up for CONTROLLER_INTERNET=1 "
	docker exec ctl timeout 5 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443'
	! docker exec nodemgr timeout 5 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443'
	@echo "--- back to the plain controller (no published port, no Tailscale, no internet)"
	$(SUDO) ./bin/khaos controller start
	[ -z "$$(docker inspect -f '{{index .Config.Labels "khaos.tailscale"}}' ctl)" ]
	[ -z "$$(docker port ctl)" ]
	! docker exec ctl timeout 5 bash -c 'exec 3<>/dev/tcp/1.1.1.1/443'
	@echo "--- give the controller the demo key"
	docker exec -i ctl sh -c 'mkdir -p ~admin/.ssh && cat >~admin/.ssh/id_ed25519' <$(KEY)
	docker exec -i ctl sh -c 'cat >~admin/.ssh/id_ed25519.pub' <$(KEY).pub
	docker exec ctl sh -c 'chown -R admin: ~admin/.ssh && chmod 700 ~admin/.ssh && chmod 600 ~admin/.ssh/id_ed25519'
	@echo "--- ...and its khaos the node manager's host key: none at first, so nothing is sent; then imported"
	docker exec -u admin ctl khaos node list 2>&1 | grep -q "khaos doesn't know its host key yet"
	$(SUDO) ./bin/khaos manager status --machine | docker exec -i -u admin ctl khaos host import -
	docker exec -u admin ctl khaos host list | grep -q "^1  *$$($(SUDO) ./bin/khaos manager status --machine | sed -n 's/^fingerprint=//p')$$"
	@echo "--- refused: 'controller' from anywhere but the host (khaos in ctl, and the node manager's gate)"
	docker exec -u admin ctl khaos controller start 2>&1 | grep -q "'controller start' runs on the host itself, not in a controller"
	docker exec -u admin ctl khaos -H 1 controller stop 2>&1 | grep -q "'controller stop' runs on the host itself (without -H)"
	docker exec -u admin ctl sh -c "printf '%s\0' --khaos-version \"\$$(khaos version | cut -d' ' -f2)\" controller apply | ssh -T -o BatchMode=yes -o StrictHostKeyChecking=accept-new nodemgr@nodemgr nodemgr" 2>&1 \
	  | grep -q "'controller' is not allowed"
	@echo "--- the controller's name: ctl.h1.khaos.internal is 10.21.1.3, from the controller and from khaos"
	docker exec ctl getent hosts ctl.h1.khaos.internal | grep -q '^10\.21\.1\.3 '
	@echo "--- its own --ssh-config entry: its fixed address, no jump, its host key pinned"
	$(SUDO) ./bin/khaos controller start --ssh-config
	sed -n '/>>> khaos-nodes: ctl /,/<<< khaos-nodes: ctl /p' ~/.ssh/config | grep -q '^  HostName 10\.21\.1\.3$$'
	! sed -n '/>>> khaos-nodes: ctl /,/<<< khaos-nodes: ctl /p' ~/.ssh/config | grep -q '^  ProxyJump'
	ssh -o StrictHostKeyChecking=yes -o BatchMode=yes ctl.h1 true
	@echo "--- from the controller, through the node manager"
	docker exec -u admin ctl khaos node add web --key-file /home/admin/.ssh/id_ed25519.pub --ssh-config
	docker exec -u admin ctl khaos node list
	docker exec web getent hosts ctl.h1.khaos.internal | grep -q '^10\.21\.1\.3 '
	@echo "--- only ctl reaches khaos: not the node manager, on the same controller network"
	wip=$$(docker inspect -f '{{(index .NetworkSettings.Networks "khaos").IPAddress}}' web); \
	  ! docker exec nodemgr timeout 5 bash -c "exec 3<>/dev/tcp/$$wip/22" && \
	  docker exec ctl timeout 5 bash -c "exec 3<>/dev/tcp/$$wip/22"
	@echo "--- refused: removing the controller while the host has khaos nodes"
	$(SUDO) ./bin/khaos controller stop 2>&1 | grep -q 'khaos nodes still exist (web)'
	[ "$$(docker inspect -f '{{.State.Running}}' ctl)" = true ]
	@echo "--- controller -> khaos node over SSH (host key and Host entry from --ssh-config)"
	docker exec -u admin ctl ssh -o StrictHostKeyChecking=yes web.h1 hostname
	@echo "--- a terminal session logs in and out cleanly (utmp present)"
	docker exec -u admin ctl ssh -tt web.h1 true >/dev/null
	! docker logs web 2>&1 | grep -q syslogin_perform_logout
	@echo "--- herdr-core: hc in the node's SSH sessions, not in the controller or node manager"
	docker exec -u admin ctl ssh web.h1 'command -v hc && hc --version'
	docker exec ctl sh -c '! command -v hc && ! command -v herdr-core'
	docker exec nodemgr sh -c '! command -v hc && ! command -v herdr-core'
	@echo "--- agent CLIs: claude, copilot, codex and gemini in the node's SSH sessions, self-updates off; not in the controller or node manager"
	docker exec -u admin ctl ssh web.h1 'claude --version && copilot --version && codex --version && gemini --version'
	@echo "    (login shells, as interactive sessions: they get the proxy and the update switches)"
	docker exec -u admin ctl ssh web.h1 'bash -lc '\''[ -n "$$HTTPS_PROXY" ] && [ "$$DISABLE_AUTOUPDATER" = 1 ] && [ "$$COPILOT_AUTO_UPDATE" = false ]'\'
	docker exec web grep -q '"enableAutoUpdate": false' /etc/gemini-cli/settings.json
	docker exec -u admin ctl ssh web.h1 '! test -w /usr/local/bin/codex && ! test -w /opt/gemini-cli/bundle/gemini.js'
	docker exec -u admin ctl ssh web.h1 'mkdir -p ~/.claude ~/.copilot && test -w ~/.claude && test -w ~/.copilot'
	docker exec ctl sh -c '! command -v claude && ! command -v copilot && ! command -v codex && ! command -v gemini && ! command -v node'
	docker exec nodemgr sh -c '! command -v claude && ! command -v copilot && ! command -v codex && ! command -v gemini && ! command -v node'
	@echo "--- gh (with git) and aws in the node's SSH sessions, the pinned versions, gh's update notices off; not in the controller or node manager"
	v=$$(sed -n 's/^ARG GH_VERSION=//p' images/khaos-node/Dockerfile); \
	  docker exec -u admin ctl ssh web.h1 'gh --version' | grep -q "^gh version $$v "
	v=$$(sed -n 's/^ARG AWSCLI_VERSION=//p' images/khaos-node/Dockerfile); \
	  docker exec -u admin ctl ssh web.h1 'aws --version' | grep -q "^aws-cli/$$v "
	docker exec -u admin ctl ssh web.h1 'git --version && ! command -v unzip'
	docker exec -u admin ctl ssh web.h1 'bash -lc '\''[ -n "$$HTTPS_PROXY" ] && [ "$$GH_NO_UPDATE_NOTIFIER" = 1 ]'\'
	docker exec -u admin ctl ssh web.h1 '! test -w /usr/local/bin/gh && ! test -w "$$(readlink -f /usr/local/bin/aws)" && ! test -w /usr/local/aws-cli'
	docker exec ctl sh -c '! command -v gh && ! command -v aws && ! command -v git'
	docker exec nodemgr sh -c '! command -v gh && ! command -v aws && ! command -v git'
	@echo "--- interactive sessions start in /workspace; 'ssh node cmd' and login shells it runs stay in ~"
	printf 'pwd; exit\n' | docker exec -i -u admin ctl ssh -tt web.h1 2>/dev/null | tr -d '\r' | grep -qx /workspace
	[ "$$(docker exec -u admin ctl ssh web.h1 pwd)" = /home/admin ]
	[ "$$(docker exec -u admin ctl ssh web.h1 'bash -lc pwd')" = /home/admin ]
	docker exec -u admin ctl ssh web.h1 'test -O /workspace && [ "$$(readlink ~/workspace)" = /workspace ]'
	docker exec ctl sh -c '! test -e /workspace' && docker exec nodemgr sh -c '! test -e /workspace'
	@echo "--- hc: its server runs from the start (the login user's, in /workspace, with the proxy; tini's child), and SSH clients attach to it"
	docker exec -u admin web sh -c 'p=$$(pgrep -u admin -xf "/usr/local/bin/herdr-core serve") && [ "$$(readlink /proc/$$p/cwd)" = /workspace ] && \
	  [ "$$(ps -o ppid= -p $$p | tr -d " ")" = 1 ] && tr "\0" "\n" </proc/$$p/environ | grep -q "^HTTPS_PROXY=." && \
	  ! tr "\0" "\n" </proc/$$p/environ | grep -q "^KHAOS_WS="'
	p=$$(docker exec web pgrep -u admin -xf "/usr/local/bin/herdr-core serve"); \
	  docker exec -u admin ctl ssh web.h1 'hc server status' | grep -q "\"pid\":$$p," && \
	  [ "$$(docker exec web pgrep -u admin -xf "/usr/local/bin/herdr-core serve")" = "$$p" ]
	@echo "--- hc: a new terminal is a login shell in /workspace (proxy, credentials), though its server was started by 'ssh node cmd' from a session"
	docker exec -u admin ctl ssh web.h1 'grep -qx '\''shell = \["env", "-u", "KHAOS_IN_WORKSPACE", "bash", "-l"\]'\'' ~/.config/herdr-core/config.toml'
	out=$$(docker exec -u admin ctl ssh web.h1 'hc server stop >/dev/null 2>&1; cd ~ && KHAOS_IN_WORKSPACE=1 hc server start >/dev/null && \
	    t=$$(hc run --bg | sed -n '\''s/.*"address":"\([^"]*\)".*/\1/p'\'') && sleep 2 && \
	    hc send "$$t" '\''echo "R:$$PWD:$${HTTPS_PROXY:+proxy}:$$(shopt -q login_shell && echo login)"'\'' >/dev/null && sleep 1 && \
	    hc read "$$t"; hc kill "$$t" >/dev/null; hc server stop >/dev/null'); \
	  echo "$$out" | tr -d '\r' | grep -qx 'R:/workspace:proxy:login' || { echo "$$out"; false; }
	@echo "    (written once, as the login user: a config already there, or a link, is left alone; none without hc, though the controller's start-up ran)"
	d=$$(sudo mktemp -d); sudo install -d -o 1000 -g 1000 -m 700 $$d/new $$d/own $$d/own/.config $$d/own/.config/herdr-core $$d/link $$d/link/.config $$d/link/.config/herdr-core $$d/ctl; \
	  echo 'notes = false' | sudo tee $$d/own/.config/herdr-core/config.toml >/dev/null; \
	  sudo ln -s /etc/khaos-hc-test $$d/link/.config/herdr-core/config.toml; \
	  for h in new own link; do docker run --rm -v $$d/$$h:/home/admin khaos-node \
	    sh -c '! test -e /etc/khaos-hc-test' >/dev/null 2>&1 || echo "$$h: wrote through the link"; done; \
	  docker run --rm -v $$d/ctl:/home/admin khaos-controller true >/dev/null 2>&1; \
	  out=$$(sudo sh -c "stat -c '%u %a' $$d/new/.config/herdr-core/config.toml; grep -c '^shell = ' $$d/new/.config/herdr-core/config.toml; \
	    cat $$d/own/.config/herdr-core/config.toml; readlink $$d/link/.config/herdr-core/config.toml; ls -A $$d/ctl | tr '\n' ' '"); \
	  sudo rm -rf $$d; echo "$$out"; \
	  [ "$$out" = "$$(printf '1000 644\n1\nnotes = false\n/etc/khaos-hc-test\n.bash_logout .bashrc .profile ')" ]
	@echo "--- start-up gives home and /workspace to the login user, but never mounts below them"
	d=$$(sudo mktemp -d); sudo mkdir $$d/ws $$d/vol; sudo touch $$d/vol/f; \
	  out=$$(docker run --rm -v $$d/ws:/workspace -v $$d/vol:/workspace/vol khaos-node \
	    stat -c '%U %n' /workspace /workspace/vol /workspace/vol/f 2>/dev/null); \
	  sudo rm -rf $$d; echo "$$out"; \
	  [ "$$out" = "$$(printf 'admin /workspace\nroot /workspace/vol\nroot /workspace/vol/f')" ]
	@echo "--- home and /workspace are kept on the host: root-only there, the login user's in the node"
	[ "$$(sudo stat -c %a:%U $(STATE)/nodes/web/data)" = 700:root ]
	@echo "    (the manager's umask: nothing it makes is world-writable, though 'docker exec' starts at 0000)"
	[ "$$(sudo stat -c %a $(STATE)/nodes/web/data/workspace)" = 755 ]
	docker exec -u admin ctl ssh web.h1 'test -O ~ && test -f ~/.bashrc && [ "$$(stat -c %a ~)" = 700 ]'
	$(SUDO) ./bin/khaos node info web | grep -q '^data: .*/nodes/web/data'
	! docker inspect -f '{{range .Mounts}}{{println .Destination}}{{end}}' ctl | grep -qx -e /workspace -e /home/admin
	@echo "--- ...and survive --replace: /workspace, ~/.claude, ~/.claude.json, ~/.copilot"
	docker exec -u admin ctl ssh web.h1 'echo w >/workspace/m && mkdir -p ~/.claude ~/.copilot && echo c >~/.claude/m && echo "{}" >~/.claude.json && echo "{}" >~/.copilot/config.json'
	docker exec -u admin ctl khaos node add web --replace
	docker exec -u admin ctl ssh web.h1 'cat /workspace/m ~/.claude/m ~/.claude.json ~/.copilot/config.json >/dev/null && test -O /workspace/m && test -O ~/.claude/m'
	@echo "--- another login user takes them over (--user dev), and back"
	$(SUDO) ./bin/khaos node add web --replace --user dev
	[ "$$(docker exec web stat -c %U /home/dev /home/dev/.claude/m /home/dev/.bashrc /workspace /workspace/m | sort -u)" = dev ]
	$(SUDO) ./bin/khaos node add web --replace
	docker exec -u admin ctl ssh web.h1 'test -O ~/.claude/m && test -O /workspace/m'
	@echo "--- node remove keeps home and /workspace; --purge deletes them"
	$(SUDO) ./bin/khaos node add old --key-file $(KEY).pub >/dev/null
	docker exec old sh -c 'echo o >/home/admin/oldfile'
	out=$$($(SUDO) ./bin/khaos node remove old 2>&1); rc=$$?; \
	  echo "$$out"; [ $$rc = 0 ] && echo "$$out" | grep -q 'kept .*/nodes/old/data'
	sudo test -f $(STATE)/nodes/old/data/home/oldfile
	out=$$($(SUDO) ./bin/khaos node remove old --purge 2>&1); rc=$$?; \
	  echo "$$out"; [ $$rc = 0 ] && echo "$$out" | grep -q 'home and /workspace'
	! sudo test -e $(STATE)/nodes/old
	@echo "--- refused: the controller's name, through the node manager (DENIED in its log)"
	before=$$($(SUDO) ./bin/khaos manager logs 99999 | wc -l); \
	  ! docker exec -u admin ctl khaos node remove ctl --purge && \
	  ! docker exec -u admin ctl khaos node add ctl --key-file /home/admin/.ssh/id_ed25519.pub && \
	  ! docker exec -u admin ctl khaos node keys ctl --key-file /home/admin/.ssh/id_ed25519.pub && \
	  [ "$$($(SUDO) ./bin/khaos manager logs 99999 | tail -n +$$((before + 1)) | grep -c 'DENIED: ctl is the host')" = 3 ]
	@echo "--- refused: 'ctl' as an alias or as a khaos node's name, also on the host"
	! docker exec -u admin ctl khaos node add x --alias ctl --key-file /home/admin/.ssh/id_ed25519.pub
	! docker container inspect x >/dev/null 2>&1
	! $(SUDO) ./bin/khaos node add y --alias nodemgr --key-file $(KEY).pub
	! $(SUDO) ./bin/khaos node add ctl --replace --key-file $(KEY).pub
	[ "$$(docker inspect -f '{{index .Config.Labels "khaos.node"}}' ctl)" = controller ]
	@echo "--- from outside (this container, not root): KHAOS_JUMP through ctl, for -H and --ssh-config"
	ssh-keygen -R 10.21.1.3 >/dev/null 2>&1 || true
	ssh -o StrictHostKeyChecking=accept-new -o BatchMode=yes admin@10.21.1.3 true
	@echo "    (the node manager's host key: fetched through the jump, recorded only with its fingerprint)"
	./bin/khaos host remove 1 >/dev/null 2>&1 || true
	KHAOS_JUMP=admin@10.21.1.3 ./bin/khaos -H 1 node list 2>&1 | grep -q "khaos doesn't know its host key yet"
	fp=$$($(SUDO) ./bin/khaos manager status --machine | sed -n 's/^fingerprint=//p'); \
	  ! KHAOS_JUMP=admin@10.21.1.3 ./bin/khaos host add 1 --fingerprint SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA </dev/null && \
	  ! ./bin/khaos host list | grep -q '^1 ' && \
	  KHAOS_JUMP=admin@10.21.1.3 ./bin/khaos host add 1 --fingerprint "$$fp" && \
	  ./bin/khaos host list | grep -q "^1  *$$fp$$"
	KHAOS_JUMP=admin@10.21.1.3 ./bin/khaos -H 1 node add out --key-file $(KEY).pub --ssh-config
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump admin@10.21.1.3$$'
	ssh -o BatchMode=yes out.h1 hostname
	KHAOS_JUMP=admin@10.21.1.3 ./bin/khaos -H 1 node remove out --purge --ssh-config
	@echo "--- as root on the host: KHAOS_JUMP (kept through sudo) is the ProxyJump of --ssh-config"
	KHAOS_JUMP=admin@10.21.1.3:22 sudo --preserve-env=KHAOS_JUMP env CONF=$(CONF) \
	  ./bin/khaos node add out --key-file $(KEY).pub --ssh-config
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump admin@10.21.1.3:22$$'
	ssh -o BatchMode=yes out.h1 hostname
	$(SUDO) ./bin/khaos node remove out --ssh-config
	@echo "--- as root on the host, no jump given: this host's controller, its key pinned"
	ssh-keygen -R 10.21.1.3 >/dev/null 2>&1
	out=$$($(SUDO) ./bin/khaos node add out --key-file $(KEY).pub --ssh-config 2>&1); \
	  rc=$$?; echo "$$out"; [ $$rc = 0 ] && echo "$$out" | grep -q "jump host: admin@10.21.1.3, this host's controller"
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump admin@10.21.1.3$$'
	ssh -o StrictHostKeyChecking=yes -o BatchMode=yes admin@10.21.1.3 true
	ssh -o BatchMode=yes out.h1 hostname
	$(SUDO) ./bin/khaos -J nobody@10.21.1.3 node remove out --ssh-config
	@echo "--- -J still wins over the controller"
	$(SUDO) ./bin/khaos -J nobody@10.21.1.3 node add out --key-file $(KEY).pub --ssh-config
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump nobody@10.21.1.3$$'
	$(SUDO) ./bin/khaos node remove out --ssh-config
	@echo "--- as root on the host, the controller stopped: the same ProxyJump, and a warning"
	docker stop ctl >/dev/null
	out=$$($(SUDO) ./bin/khaos node add out --key-file $(KEY).pub --ssh-config 2>&1); \
	  rc=$$?; echo "$$out"; \
	  [ $$rc = 0 ] && echo "$$out" | grep -q 'the controller ctl is exited'
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump admin@10.21.1.3$$'
	$(SUDO) ./bin/khaos node list 2>&1 | grep -q 'the controller ctl is exited'
	@echo "    ('controller start' starts it again)"
	$(SUDO) ./bin/khaos controller start 2>&1 | grep -q 'starting ctl'
	$(SUDO) ./bin/khaos node remove out --purge --ssh-config
	@echo "--- the controller is back for the rest of the demo"
	for i in $$(seq 1 20); do ssh -o BatchMode=yes -o ConnectTimeout=2 admin@10.21.1.3 true 2>/dev/null && break; sleep 1; done
	docker exec -u admin ctl ssh -o BatchMode=yes web.h1 true
	@echo "--- a leftover SSH_JUMP in khaos.conf is silently ignored (no compatibility warning)"
	t=$$(mktemp); { cat $(CONF); echo 'SSH_JUMP=admin@old.example'; } >$$t; \
	  out=$$(sudo env CONF=$$t ./bin/khaos node list 2>&1); rc=$$?; rm -f $$t; \
	  echo "$$out"; [ $$rc = 0 ] && ! echo "$$out" | grep -q SSH_JUMP
	@echo "--- edge proxy: allow a domain from the controller, then use it from the khaos node"
	$(SUDO) ./bin/khaos proxy start --update-nodes
	@echo "--- the proxy comes back after restarts (no stale PID file)"
	for i in 1 2 3 4 5; do docker restart edge-proxy >/dev/null; sleep 3; \
	  [ "$$(docker inspect -f '{{.State.Status}}/{{.RestartCount}}' edge-proxy)" = running/0 ] \
	    || { docker logs --tail 5 edge-proxy; exit 1; }; done
	@echo "--- the proxy starts even with a huge open-file limit (Squid is capped at 65536)"
	@echo "    (the kernel's ceiling, fs.nr_open: a container can't be given more)"
	docker rm -f khaos-fdtest >/dev/null 2>&1 || true
	n=$$(cat /proc/sys/fs/nr_open); [ "$$n" -gt 65536 ] || exit 1; \
	  docker run -d --name khaos-fdtest --ulimit nofile=$$n:$$n khaos-proxy >/dev/null; \
	  sleep 5; docker exec khaos-fdtest grep -q 'With 65536 file descriptors' /var/log/squid/cache.log; \
	  rc=$$?; docker rm -f khaos-fdtest >/dev/null; exit $$rc
	docker exec -u admin ctl khaos proxy domains add .example.com
	docker exec web curl -sS -o /dev/null -w '%{http_code} via proxy\n' --max-time 10 https://example.com
	@echo "--- refused: a domain that isn't listed (the proxy says 403)"
	out=$$(docker exec web curl -sS -o /dev/null --max-time 10 https://example.org 2>&1); rc=$$?; echo "$$out"; \
	  [ $$rc = 56 ] && echo "$$out" | grep -q 'CONNECT tunnel failed, response 403'
	docker exec -u admin ctl khaos proxy domains remove .example.com
	@echo "--- khaos-setup.sh test with the controller up: its section passes, checks run from ctl's address"
	$(SUDO) ./khaos-setup.sh test
	@echo "--- ...and fails (non-zero) with a second controller and ctl stopped, naming them"
	@echo "    (the FAIL lines below are expected: they're what this step checks for)"
	docker run -d --name khaos-fake --label khaos.node=controller --network khaos-controller alpine:3 sleep 300 >/dev/null
	docker stop ctl >/dev/null
	out=$$($(SUDO) ./khaos-setup.sh test 2>&1); rc=$$?; docker container rm -f khaos-fake >/dev/null; docker start ctl >/dev/null; \
	  echo "$$out" | grep -E 'FAIL|result'; [ $$rc != 0 ] && \
	  echo "$$out" | grep -q 'FAIL.*exactly one controller, ctl (found: ctl khaos-fake)' && \
	  echo "$$out" | grep -q 'FAIL.*ctl is running (exited)' && \
	  echo "$$out" | grep -q 'FAIL.*nothing else on the controller network (found: khaos-fake)'
	@echo "    (and it cleaned up its test containers anyway)"
	[ -z "$$(docker ps -aq --filter name=khaos-t-)" ]
	for i in $$(seq 1 20); do ssh -o BatchMode=yes -o ConnectTimeout=2 admin@10.21.1.3 true 2>/dev/null && break; sleep 1; done
	@echo "--- refused: a remote client (TS_MODE=remote) on a khaos host's network"
	out=$$(docker run --rm --network khaos-controller -e TS_MODE=remote khaos-controller 2>&1); rc=$$?; \
	  echo "$$out"; [ $$rc != 0 ] && echo "$$out" | grep -q 'a remote client runs off-host'
	docker exec -u admin ctl khaos node remove web --purge --ssh-config
	! sudo test -e $(STATE)/nodes/web
	@echo "--- no khaos nodes left: the controller can be removed (keys kept without --purge)"
	$(SUDO) ./bin/khaos controller stop --ssh-config
	[ -z "$$(docker ps -aq --filter label=khaos.node=controller)" ]
	! grep -q '^# >>> khaos-nodes: ctl ' ~/.ssh/config
	@echo "--- with ctl's container gone, remote callers still can't touch its name or its keys"
	sum=$$(sudo sh -c 'cat $(STATE)/nodes/ctl/authorized_keys/* $(STATE)/nodes/ctl/hostkeys/*.pub' | sha256sum); \
	  ! ./bin/khaos -H 1 --via 10.21.1.4 node remove ctl --purge && \
	  ! ./bin/khaos -H 1 --via 10.21.1.4 node add ctl --key-file $(KEY).pub && \
	  ! docker container inspect ctl >/dev/null 2>&1 && \
	  [ "$$(sudo sh -c 'cat $(STATE)/nodes/ctl/authorized_keys/* $(STATE)/nodes/ctl/hostkeys/*.pub' | sha256sum)" = "$$sum" ]
	@echo "--- ...and no khaos node can be added until it's back"
	$(SUDO) ./bin/khaos node add late --key-file $(KEY).pub 2>&1 | grep -q 'no controller yet'
	@echo "--- 'controller start' brings it back with the same keys and host key, like 'manager start'"
	sum=$$(sudo sh -c 'cat $(STATE)/nodes/ctl/authorized_keys/* $(STATE)/nodes/ctl/hostkeys/*.pub' | sha256sum); \
	  $(SUDO) ./bin/khaos controller start 2>&1 | grep -q 'starting the controller ctl' && \
	  [ "$$(docker inspect -f '{{.State.Running}}' ctl)" = true ] && \
	  [ "$$(sudo sh -c 'cat $(STATE)/nodes/ctl/authorized_keys/* $(STATE)/nodes/ctl/hostkeys/*.pub' | sha256sum)" = "$$sum" ]
	$(SUDO) ./bin/khaos controller stop 2>&1 | grep -q "keys kept; 'controller start' brings it back"
	@echo "--- the old names are gone: 'controller apply' and 'controller remove'"
	$(SUDO) ./bin/khaos controller apply 2>&1 | grep -q "controller: no command 'apply'"
	$(SUDO) ./bin/khaos controller remove 2>&1 | grep -q "controller: no command 'remove'"
	@echo "--- --purge: its keys and host key are gone too"
	$(SUDO) ./bin/khaos controller stop --purge
	! sudo test -e $(STATE)/nodes/ctl
	./bin/khaos host remove 1   # your own khaos's record, from 'host add' above

suite: up $(IMAGES) hostbin ## one suite in tests/, from a clean start: make suite SUITE=volumes
	sudo install -d -m 755 /srv/khaos-test   # MOUNT_ROOTS in the dev conf
	KEY=$(KEY) tests/$(SUITE).sh

down: ## remove nodes, proxy, networks, rules and CoreDNS (sandbox)
	@# everything below goes through the node manager, which must run these scripts:
	@# recreate it from the current image first (refused otherwise)
	-! docker container inspect nodemgr >/dev/null 2>&1 || $(SUDO) ./bin/khaos manager start >/dev/null
	-$(SUDO) ./bin/khaos proxy stop
	-for n in $$(docker ps -a --filter label=khaos.node=khaos --format '{{.Names}}'); do \
	  $(SUDO) ./bin/khaos node remove $$n --purge; done
	-$(SUDO) ./bin/khaos controller stop --purge
	-$(SUDO) ./bin/khaos manager stop
	$(SUDO) ./khaos-setup.sh down

clean: down ## also delete sandbox state and images
	sudo rm -rf /etc/khaos-dev /srv/khaos-test
	-docker image rm khaos-node khaos-controller khaos-nodemgr khaos-proxy khaos-wg
