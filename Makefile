# Dev tasks. Meant for the dev container (.devcontainer/), where Docker is
# Docker-in-Docker — `up`, `test`, `demo` change networking inside that sandbox only.

CONF ?= $(CURDIR)/.devcontainer/khaos.dev.conf
export CONF
SUDO  = sudo env CONF=$(CONF)
STATE := $(shell bash -c '. "$$1" && echo "$$STATE_DIR"' _ $(CONF))
# the invoking user's key, also under sudo
KEY  ?= $(shell getent passwd "$${SUDO_USER:-$$(id -un)}" | cut -d: -f6)/.ssh/id_ed25519

SCRIPTS     = khaos-setup.sh khaos-nodes.sh images/khaos-node/entrypoint.sh \
              images/controller-node/ts-entrypoint.sh images/nodemgr/nodemgr-run images/edge-proxy/entrypoint.sh \
              .devcontainer/post-create.sh
DOCKERFILES = images/khaos-node/Dockerfile images/controller-node/Dockerfile images/nodemgr/Dockerfile images/edge-proxy/Dockerfile images/wg-tools/Dockerfile

.PHONY: help lint images up test demo down clean

help:
	@grep -E '^[a-z-]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-8s %s\n", $$1, $$2}'

lint: ## shellcheck all scripts, hadolint all Dockerfiles
	shellcheck -x $(SCRIPTS)
	@for f in $(DOCKERFILES); do echo "hadolint $$f"; docker run --rm -i hadolint/hadolint < $$f || exit 1; done

images: ## build khaos-base, khaos-node, khaos-controller, khaos-nodemgr, khaos-proxy and khaos-wg
	docker build --target base -t khaos-base images/khaos-node/
	docker build -t khaos-node images/khaos-node/
	docker build -f images/controller-node/Dockerfile -t khaos-controller .
	docker build -f images/nodemgr/Dockerfile -t khaos-nodemgr .
	docker build -t khaos-proxy images/edge-proxy/
	docker build -t khaos-wg images/wg-tools/

up: ## create edge/khaos/controller networks, rules and CoreDNS (sandbox)
	$(SUDO) ./khaos-setup.sh up

test: up ## run khaos-setup.sh's isolation/DNS tests
	$(SUDO) ./khaos-setup.sh test

demo: up images ## start the node manager, then add/list/remove a khaos node through it
	$(SUDO) ./khaos-nodes.sh manager start --key-file $(KEY).pub
	$(SUDO) ./khaos-nodes.sh node add ctl --controller --ip 10.21.1.10 --key-file $(KEY).pub
	@echo "--- give the controller the demo key"
	docker exec -i ctl sh -c 'mkdir -p ~admin/.ssh && cat >~admin/.ssh/id_ed25519' <$(KEY)
	docker exec -i ctl sh -c 'cat >~admin/.ssh/id_ed25519.pub' <$(KEY).pub
	docker exec ctl sh -c 'chown -R admin: ~admin/.ssh && chmod 700 ~admin/.ssh && chmod 600 ~admin/.ssh/id_ed25519'
	@echo "--- from the controller, through the node manager"
	docker exec -u admin ctl khaos-nodes node add web --key-file /home/admin/.ssh/id_ed25519.pub --ssh-config
	docker exec -u admin ctl khaos-nodes node list
	@echo "--- controller -> khaos node over SSH (host key and Host entry from --ssh-config)"
	docker exec -u admin ctl ssh -o StrictHostKeyChecking=yes web.h1 hostname
	@echo "--- a terminal session logs in and out cleanly (utmp present)"
	docker exec -u admin ctl ssh -tt web.h1 true >/dev/null
	! docker logs web 2>&1 | grep -q syslogin_perform_logout
	@echo "--- herdr-core: hc in the node's SSH sessions, not in the controller or node manager"
	docker exec -u admin ctl ssh web.h1 'command -v hc && hc --version'
	docker exec ctl sh -c '! command -v hc && ! command -v herdr-core'
	docker exec nodemgr sh -c '! command -v hc && ! command -v herdr-core'
	@echo "--- agent CLIs: claude and copilot in the node's SSH sessions, self-updates off; not in the controller or node manager"
	docker exec -u admin ctl ssh web.h1 'claude --version && copilot --version'
	@echo "    (login shells, as interactive sessions: they get the proxy and the update switches)"
	docker exec -u admin ctl ssh web.h1 'bash -lc '\''[ -n "$$HTTPS_PROXY" ] && [ "$$DISABLE_AUTOUPDATER" = 1 ] && [ "$$COPILOT_AUTO_UPDATE" = false ]'\'
	docker exec -u admin ctl ssh web.h1 'mkdir -p ~/.claude ~/.copilot && test -w ~/.claude && test -w ~/.copilot'
	docker exec ctl sh -c '! command -v claude && ! command -v copilot'
	docker exec nodemgr sh -c '! command -v claude && ! command -v copilot'
	@echo "--- refused: the controller's name, through the node manager (DENIED in its log)"
	before=$$($(SUDO) ./khaos-nodes.sh manager logs 99999 | wc -l); \
	  ! docker exec -u admin ctl khaos-nodes node remove ctl --purge && \
	  ! docker exec -u admin ctl khaos-nodes node add ctl --key-file /home/admin/.ssh/id_ed25519.pub && \
	  ! docker exec -u admin ctl khaos-nodes node keys ctl --key-file /home/admin/.ssh/id_ed25519.pub && \
	  [ "$$($(SUDO) ./khaos-nodes.sh manager logs 99999 | tail -n +$$((before + 1)) | grep -c 'DENIED: ctl is the host')" = 3 ]
	@echo "--- refused: 'ctl' as an alias or as a khaos node's name, also on the host"
	! docker exec -u admin ctl khaos-nodes node add x --alias ctl --key-file /home/admin/.ssh/id_ed25519.pub
	! docker container inspect x >/dev/null 2>&1
	! $(SUDO) ./khaos-nodes.sh node add y --alias nodemgr --key-file $(KEY).pub
	! $(SUDO) ./khaos-nodes.sh node add ctl --replace --key-file $(KEY).pub
	[ "$$(docker inspect -f '{{index .Config.Labels "khaos.node"}}' ctl)" = controller ]
	@echo "--- from outside (this container, not root): KHAOS_JUMP through ctl, for -H and --ssh-config"
	ssh-keygen -R 10.21.1.10 >/dev/null 2>&1 || true
	ssh -o StrictHostKeyChecking=accept-new -o BatchMode=yes admin@10.21.1.10 true
	KHAOS_JUMP=admin@10.21.1.10 ./khaos-nodes.sh -H 1 node add out --key-file $(KEY).pub --ssh-config
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump admin@10.21.1.10$$'
	ssh -o BatchMode=yes out.h1 hostname
	KHAOS_JUMP=admin@10.21.1.10 ./khaos-nodes.sh -H 1 node remove out --purge --ssh-config
	@echo "--- as root on the host: KHAOS_JUMP (kept through sudo) is the ProxyJump of --ssh-config"
	KHAOS_JUMP=admin@10.21.1.10:22 sudo --preserve-env=KHAOS_JUMP env CONF=$(CONF) \
	  ./khaos-nodes.sh node add out --key-file $(KEY).pub --ssh-config
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump admin@10.21.1.10:22$$'
	ssh -o BatchMode=yes out.h1 hostname
	$(SUDO) ./khaos-nodes.sh node remove out --ssh-config
	@echo "--- as root on the host, no jump given: a controller of this host, its key pinned"
	ssh-keygen -R 10.21.1.10 >/dev/null 2>&1
	out=$$($(SUDO) ./khaos-nodes.sh node add out --key-file $(KEY).pub --ssh-config 2>&1); \
	  rc=$$?; echo "$$out"; [ $$rc = 0 ] && echo "$$out" | grep -q 'jump host: admin@10.21.1.10, a controller on this host'
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump admin@10.21.1.10$$'
	ssh -o StrictHostKeyChecking=yes -o BatchMode=yes admin@10.21.1.10 true
	ssh -o BatchMode=yes out.h1 hostname
	$(SUDO) ./khaos-nodes.sh -J nobody@10.21.1.10 node remove out --ssh-config
	@echo "--- -J still wins over the controller"
	$(SUDO) ./khaos-nodes.sh -J nobody@10.21.1.10 node add out --key-file $(KEY).pub --ssh-config
	sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump nobody@10.21.1.10$$'
	$(SUDO) ./khaos-nodes.sh node remove out --ssh-config
	@echo "--- as root on the host, no jump and no running controller: no ProxyJump, a warning"
	docker stop ctl >/dev/null
	out=$$($(SUDO) ./khaos-nodes.sh node add out --key-file $(KEY).pub --ssh-config 2>&1); \
	  rc=$$?; docker start ctl >/dev/null; echo "$$out"; \
	  [ $$rc = 0 ] && echo "$$out" | grep -q 'no jump host: no running controller on this host'
	! sed -n '/>>> khaos-nodes: out /,/<<< khaos-nodes: out /p' ~/.ssh/config | grep -q '^  ProxyJump'
	$(SUDO) ./khaos-nodes.sh node remove out --purge --ssh-config
	@echo "--- the controller is back for the rest of the demo"
	for i in $$(seq 1 20); do ssh -o BatchMode=yes -o ConnectTimeout=2 admin@10.21.1.10 true 2>/dev/null && break; sleep 1; done
	docker exec -u admin ctl ssh -o BatchMode=yes web.h1 true
	@echo "--- a leftover SSH_JUMP in khaos.conf is silently ignored (no compatibility warning)"
	t=$$(mktemp); { cat $(CONF); echo 'SSH_JUMP=admin@old.example'; } >$$t; \
	  out=$$(sudo env CONF=$$t ./khaos-nodes.sh node list 2>&1); rc=$$?; rm -f $$t; \
	  echo "$$out"; [ $$rc = 0 ] && ! echo "$$out" | grep -q SSH_JUMP
	@echo "--- edge proxy: allow a domain from the controller, then use it from the khaos node"
	$(SUDO) ./khaos-nodes.sh proxy start --update-nodes
	@echo "--- the proxy comes back after restarts (no stale PID file)"
	for i in 1 2 3 4 5; do docker restart edge-proxy >/dev/null; sleep 3; \
	  [ "$$(docker inspect -f '{{.State.Status}}/{{.RestartCount}}' edge-proxy)" = running/0 ] \
	    || { docker logs --tail 5 edge-proxy; exit 1; }; done
	@echo "--- the proxy starts even with a huge open-file limit (Squid is capped at 65536)"
	docker rm -f khaos-fdtest >/dev/null 2>&1 || true
	docker run -d --name khaos-fdtest --ulimit nofile=1073741816:1073741816 khaos-proxy >/dev/null; \
	  sleep 5; docker exec khaos-fdtest grep -q 'With 65536 file descriptors' /var/log/squid/cache.log; \
	  rc=$$?; docker rm -f khaos-fdtest >/dev/null; exit $$rc
	docker exec -u admin ctl khaos-nodes proxy domains add .example.com
	docker exec web curl -sS -o /dev/null -w '%{http_code} via proxy\n' --max-time 10 https://example.com
	@echo "--- refused: a domain that isn't listed"
	-docker exec web curl -sS -o /dev/null --max-time 10 https://example.org
	docker exec -u admin ctl khaos-nodes proxy domains remove .example.com
	docker exec -u admin ctl khaos-nodes node remove web --purge --ssh-config
	@echo "--- with ctl's container gone, remote callers still can't touch its name or its keys"
	sum=$$(sudo sh -c 'cat $(STATE)/nodes/ctl/authorized_keys/* $(STATE)/nodes/ctl/hostkeys/*.pub' | sha256sum); \
	  docker container stop ctl >/dev/null && docker container rm ctl >/dev/null && \
	  ! ./khaos-nodes.sh -H 1 --via 10.21.1.4 node remove ctl --purge && \
	  ! ./khaos-nodes.sh -H 1 --via 10.21.1.4 node add ctl --key-file $(KEY).pub && \
	  ! docker container inspect ctl >/dev/null 2>&1 && \
	  [ "$$(sudo sh -c 'cat $(STATE)/nodes/ctl/authorized_keys/* $(STATE)/nodes/ctl/hostkeys/*.pub' | sha256sum)" = "$$sum" ]

down: ## remove nodes, proxy, networks, rules and CoreDNS (sandbox)
	-$(SUDO) ./khaos-nodes.sh proxy stop
	-$(SUDO) ./khaos-nodes.sh node remove ctl --purge
	-$(SUDO) ./khaos-nodes.sh manager stop
	$(SUDO) ./khaos-setup.sh down

clean: down ## also delete sandbox state and images
	sudo rm -rf /etc/khaos-dev
	-docker image rm khaos-node khaos-controller khaos-nodemgr khaos-proxy khaos-wg
