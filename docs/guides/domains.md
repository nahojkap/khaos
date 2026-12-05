# Allowing domains

Letting khaos nodes reach a domain through the edge proxy.

Every host runs its own proxy, and they all share one **global** domain list. Add or
remove a domain on any host, or from any host's controller through any node manager,
and every host's proxy picks it up. A host can also keep **local** entries that never
leave it.

```bash
# on a host (as root); from a controller, or a client with -H ID: without sudo
sudo khaos proxy domains add .github.com deb.debian.org   # global: all hosts
sudo khaos proxy domains add --local mirror.internal.lan  # this host only
sudo khaos proxy domains remove deb.debian.org            # removed on all hosts
sudo khaos proxy domains list                             # global + local, with what's covered
khaos -H 1,2,3 proxy sync                                 # sync now instead of waiting
khaos -H 2 proxy logs 50                                  # recent requests on host 2
```
