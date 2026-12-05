# khaos-setup.sh commands

What `khaos-setup.sh` does: a host's networks, firewall, WireGuard peers and DNS. Run it as
root on the host: `sudo /opt/khaos/khaos-setup.sh COMMAND` after `install.sh --host`
(`sudo ./khaos-setup.sh` in a checkout). (khaos's own commands: [commands.md](commands.md).)

| Command | |
|---|---|
| `up` / `apply` / `down` | create / re-apply / remove networks, WireGuard, rules, CoreDNS |
| `wg-keys` | create this host's key; print the `peer add` line for other hosts |
| `peer add LINE` · `peer add ID KEY TAILNET-IP:PORT [SYNCKEY]` · `peer remove ID` · `peer list` | manage WireGuard peers (the endpoint: that host's `ctl` on the tailnet); `add` and `remove` apply at once, unless `--no-apply` |
| `test` | isolation, tunnel and DNS checks with throwaway containers |
| `status` | networks, tunnel, rules |
| `hosts` / `dns-watch` | regenerate DNS records now / keep them in sync |
| `install-service` | systemd units for boot and DNS sync |

It reads the same `khaos.conf` as khaos ([configuration](configuration.md)); `CONF=`
picks another (`sudo env CONF=/path/khaos.conf /opt/khaos/khaos-setup.sh up`).
