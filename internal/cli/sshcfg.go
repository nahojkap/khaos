package cli

import (
	"context"
	"fmt"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nahojkap/khaos/internal/controller"
	"github.com/nahojkap/khaos/internal/errs"
	nodemgr "github.com/nahojkap/khaos/internal/manager"
	"github.com/nahojkap/khaos/internal/sshconfig"
	"github.com/nahojkap/khaos/internal/util"
)

// --ssh-config: the node in the caller's own ~/.ssh/config and its host key in their
// ~/.ssh/known_hosts, or taken out again. Done where khaos runs; under sudo, in the files
// of the user who ran it. The node's details come from its host's node manager.

// sshOption is --ssh-config, as the commands that have it show it.
var sshOption = Option{"--ssh-config", "", "also in your ~/.ssh/config and known_hosts"}

// sshEdit is what --ssh-config does after a command: add or remove name's entry.
type sshEdit struct {
	add  bool
	name string
}

// sshConfigOf is what --ssh-config does after the command at path.
func sshConfigOf(path string, in *Input) sshEdit {
	switch path {
	case "node add", "node remove":
		return sshEdit{path == "node add", in.Args[0]}
	case "controller start", "controller stop":
		return sshEdit{path == "controller start", controller.Name}
	}
	return sshEdit{path == "manager start", nodemgr.Name}
}

// sshConfig changes the caller's ssh files for e, the node on w's host.
func (a *App) sshConfig(ctx context.Context, g Globals, w *where, e sshEdit) error {
	owner := a.env("SUDO_USER")
	if owner == "" {
		owner = a.User()
	}
	u, err := a.LookupUser(owner)
	if err != nil || u.HomeDir == "" {
		return &errs.Error{What: "--ssh-config: can't find the home folder of " + util.Printable(owner), Cause: err}
	}
	files := sshconfig.Files{Config: filepath.Join(u.HomeDir, ".ssh", "config"), KnownHosts: filepath.Join(u.HomeDir, ".ssh", "known_hosts")}
	host := w.id().String()
	if e.add {
		err = a.sshAdd(ctx, g, w, files, e.name)
	} else {
		err = a.sshRemove(files, w, e.name, host)
	}
	if err != nil {
		return err
	}
	// files in the owner's home stay theirs, even under sudo
	if uid, gid, ok := ids(u); ok && a.Euid() == 0 && uid != 0 {
		if err := sshconfig.Own(u.HomeDir, uid, gid, files.Config, files.KnownHosts); err != nil {
			return &errs.Error{What: "--ssh-config: can't give " + files.Config + " back to " + owner, Why: err.Error(), Cause: err}
		}
	}
	return nil
}

func ids(u *user.User) (uid, gid int, ok bool) {
	uid, err1 := strconv.Atoi(u.Uid)
	gid, err2 := strconv.Atoi(u.Gid)
	return uid, gid, err1 == nil && err2 == nil
}

func (a *App) sshAdd(ctx context.Context, g Globals, w *where, files sshconfig.Files, name string) error {
	f, err := a.facts(ctx, g, w, name)
	if err != nil {
		return err
	}
	host := w.id().String()
	switch {
	case f["fqdn"] == "":
		return &errs.Error{What: fmt.Sprintf("--ssh-config: no details for %s from host %s", name, host)}
	case f["hostkey"] == "":
		return &errs.Error{What: fmt.Sprintf("--ssh-config: %s has no host key yet", name), Fix: []string{"check 'docker logs " + name + "' on host " + host}}
	}
	e := sshconfig.Entry{
		Node: name, Host: f["host"], Role: f["role"], Short: f["short"], HostName: f["hostname"], User: f["user"],
		PubPort: f["pubport"], HostKey: f["hostkey"], Names: []string{f["short"], f["fqdn"]},
	}
	if e.HostName == "" {
		e.HostName = f["fqdn"]
	}
	if f["ip"] != "" {
		e.Names = append(e.Names, f["ip"])
	}
	e.Jump = a.jump(g, true, w.onHost)
	jumpKey := ""
	if e.Jump == "" && a.env("KHAOS_HOST") == "" && e.PubPort == "" {
		switch {
		case w.onHost && name == controller.Name:
			// the controller itself: its entry has its fixed address, the host reaches it
		case w.onHost:
			// no jump given: this host's controller (its key comes from here: pinned too)
			e.Jump, jumpKey = a.hostController(ctx, g)
		case a.env("SUDO_USER") != "":
			// sudo resets the environment: a KHAOS_JUMP from the shell's profile is gone
			a.UI.Warnf("no jump host: sudo drops KHAOS_JUMP — run: sudo --preserve-env=KHAOS_JUMP khaos …  (or pass -J)")
		}
	}
	if err := files.Add(e); err != nil {
		return &errs.Error{What: "--ssh-config: can't change " + files.Config, Why: err.Error(), Cause: err}
	}
	via := ""
	if e.Jump != "" {
		via = " (ProxyJump " + e.Jump + ")"
	}
	a.UI.Logf("%s: added Host %s%s", files.Config, e.Short, via)
	keyType, _, _ := strings.Cut(e.HostKey, " ")
	a.UI.Logf("%s: %s key for %s", files.KnownHosts, keyType, strings.Join(e.Names, ","))
	jn := sshconfig.JumpName(e.Jump)
	if jumpKey != "" {
		if err := files.Pin(jn, jumpKey); err != nil {
			return &errs.Error{What: "--ssh-config: can't change " + files.KnownHosts, Why: err.Error(), Cause: err}
		}
		t, _, _ := strings.Cut(jumpKey, " ")
		a.UI.Logf("%s: %s key for jump host %s", files.KnownHosts, t, jn)
	}
	// the bastion's key can't come from the node's host (it's usually on another one):
	// ssh asks for it on first use, which tools that don't ask can't answer
	if e.Jump != "" && !files.Known(jn) {
		hint := "ssh " + e.Jump
		if hp := e.Jump[strings.IndexByte(e.Jump, '@')+1:]; strings.Contains(hp, ":") {
			i := strings.LastIndexByte(e.Jump, ':')
			hint = "ssh -p " + e.Jump[i+1:] + " " + e.Jump[:i]
		}
		a.UI.Warnf("the key of jump host %s isn't in %s yet — connect once by hand (%s) to accept it", e.Jump, files.KnownHosts, hint)
	}
	return nil
}

// hostController is this host's controller as a jump host, USER@ADDRESS, and its host
// key; nothing without one.
func (a *App) hostController(ctx context.Context, g Globals) (jump, key string) {
	w, err := a.where(ctx, Globals{}, "node info")
	if err != nil {
		return "", ""
	}
	f, err := a.facts(ctx, g, w, controller.Name)
	if err != nil || f["user"] == "" || f["hostkey"] == "" {
		a.UI.Warnf("no jump host: this host has no controller — khaos controller start, or pass -J")
		return "", ""
	}
	jump = f["user"] + "@" + fmt.Sprintf("%s.%s.3", w.ctrlPrefix, w.local.id)
	a.UI.Logf("jump host: %s, this host's controller (-J or KHAOS_JUMP to pick another)", jump)
	if st := f["status"]; st != "running" {
		a.UI.Warnf("the controller %s is %s — the jump works once it runs: khaos controller start", controller.Name, st)
	}
	return jump, f["hostkey"]
}

func (a *App) sshRemove(files sshconfig.Files, w *where, name, host string) error {
	d := w.domain
	// names it may have without a block (pasted by hand)
	had, err := files.Remove(name, host, name+".h"+host, name+".h"+host+"."+d, name+".ctl.h"+host, name+".ctl.h"+host+"."+d)
	if err != nil {
		return &errs.Error{What: "--ssh-config: can't change " + files.Config, Why: err.Error(), Cause: err}
	}
	if had {
		a.UI.Logf("removed %s (host %s) from %s and %s", name, host, files.Config, files.KnownHosts)
	} else {
		a.UI.Logf("no entry for %s (host %s) in %s; cleared any %s keys for its names", name, host, files.Config, files.KnownHosts)
	}
	return nil
}

// localWhere is this host's node manager, for a command that ran on the host itself.
func (a *App) localWhere(ctx context.Context, what string) (*where, error) {
	h, err := a.here(ctx, what)
	if err != nil {
		return nil, err
	}
	return &where{local: h, onHost: true, ctrlPrefix: h.ctrlPrefx, domain: h.domain}, nil
}
