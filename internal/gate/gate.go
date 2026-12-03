package gate

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/nahojkap/khaos/internal/conf"
	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui"
	"github.com/nahojkap/khaos/internal/util"
)

// Where the node manager keeps what the gate reads. They come from the image and the
// host's mounts, never from the caller.
const (
	ConfPath     = "/opt/khaos/khaos.conf"              // the host's khaos.conf, read-only
	SyncKeysPath = "/etc/ssh/sync_keys/authorized_keys" // the other hosts' sync keys
	ConsolePath  = "/proc/1/fd/2"                       // the container's log
	LogName      = "khaos-nodemgr.log"                  // in $STATE_DIR
	maxInput     = 4 << 20                              // bytes of arguments on stdin
)

// Gate is the gate, with the outside world it needs.
type Gate struct {
	Env    []string
	Stdin  io.Reader
	UI     ui.UI
	Roles  RoleFunc
	Script string // what runs an allowed command
	// Exec replaces this process; it returns only if it fails.
	Exec  func(path string, argv, env []string) error
	Umask func(mask int) int
	Now   func() time.Time
	// Conf, SyncKeys and Console are paths; the constants above in the node manager.
	Conf, SyncKeys, Console string
	// Ported is the Go code for an allowed command, run in this process; nil (or a nil
	// Handler) while khaos-nodes.sh still runs it.
	Ported func(args []string) Handler
}

// Handler runs an allowed command in the gate's process.
type Handler func(ctx context.Context, r *Request) error

// Request is an allowed command, with what the gate knows about it: what the script
// gets in its environment.
type Request struct {
	Args     []string                // without the secrets
	Trust    string                  // TrustHost or TrustRemote
	Client   string                  // the caller, as the audit log has it
	StateDir string                  // the host's $STATE_DIR, from khaos.conf
	HostID   string                  // its HOST_ID, as khaos.conf has it: unchecked, maybe ""
	Secrets  map[string]model.Secret // by the variable the script would get: EnvCredValue, …
}

// Run reads a command from stdin and runs it if the caller may.
func (g *Gate) Run(ctx context.Context) error {
	g.Umask(0o022) // docker exec (the host's calls) starts with 0000: no world-writable files
	env := environ(g.Env)
	c := identify(env, store.Read)
	cf, stateDir, err := loadConf(g.Conf)
	if err != nil {
		return err
	}
	a := &auditor{log: filepath.Join(stateDir, LogName), console: g.Console, now: g.Now, caller: c, warn: g.UI.Warnf}

	args, err := readArgs(g.Stdin)
	if err != nil {
		return refuse(a, err.Error(), nil)
	}
	keys, err := store.Read(g.SyncKeys)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		g.UI.Warnf("can't read the sync keys (%s): %s", g.SyncKeys, util.Printable(err.Error()))
	}
	d, err := Decide(ctx, c, isSyncKey(c.Key, keys), args, g.Roles)
	var den *Denial
	switch {
	case errors.As(err, &den):
		return refuse(a, den.Msg, args)
	case err != nil:
		a.write("FAILED: can't check the command: " + command(args))
		return docker.Explain("can't check the command", err)
	}
	if d.Audit {
		a.write(command(args))
	}
	if g.Ported != nil {
		if h := g.Ported(d.Args); h != nil {
			r := d.request(c, stateDir)
			r.HostID, _ = cf.Scalar("HOST_ID")
			return h(ctx, r)
		}
	}
	err = g.Exec(g.Script, append([]string{g.Script}, d.Args...), d.environ(g.Env, c))
	return &errs.Error{
		What:  "the node manager can't run " + g.Script,
		Why:   "its image is broken",
		Fix:   []string{"on its host: khaos-nodes.sh manager start"},
		Cause: err,
	}
}

// refuse logs a denial and is the error the caller sees; args, if known, go in the log.
func refuse(a *auditor, msg string, args []string) error {
	msg = util.Printable(msg)
	line := "DENIED: " + msg
	if args != nil {
		line += " — " + command(args)
	}
	a.write(line)
	return &errs.Error{What: msg, Exit: errs.ExitUsage}
}

// loadConf is the host's khaos.conf, and the $STATE_DIR it names.
func loadConf(path string) (*conf.Conf, string, error) {
	c, err := conf.Load(path)
	if err == nil {
		var dir string
		if dir, err = c.StateDir(); err == nil {
			return c, dir, nil
		}
	}
	return nil, "", &errs.Error{
		What:  "the node manager can't read the host's khaos.conf",
		Why:   util.Printable(err.Error()),
		Fix:   []string{"keep khaos.conf to plain NAME=VALUE and NAME=( … ) lines, then on its host: khaos-nodes.sh manager start"},
		Cause: err,
	}
}

// readArgs splits stdin at NULs, as 'mapfile -d ""' did: every argument ends with one;
// a last one without it counts too.
func readArgs(r io.Reader) ([]string, error) {
	data, err := io.ReadAll(io.LimitReader(r, maxInput+1))
	switch {
	case err != nil:
		return nil, errors.New("can't read the command")
	case len(data) > maxInput:
		return nil, errors.New("too much input")
	case len(data) == 0:
		return nil, nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\x00"), "\x00"), nil
}

func (d *Decision) request(c Caller, stateDir string) *Request {
	r := &Request{Args: d.Args, Trust: d.Trust, Client: c.String(), StateDir: stateDir}
	if len(d.Secrets) > 0 {
		r.Secrets = make(map[string]model.Secret, len(d.Secrets))
		for k, v := range d.Secrets {
			r.Secrets[k] = model.NewSecret(v)
		}
	}
	return r
}

// what the gate sets for the script; never taken from the caller's environment
var gateEnv = []string{"NODEMGR", "KHAOS_TRUST", "KHAOS_CLIENT", "KHAOS_CALLER", EnvCredValue, EnvTSAuthKey}

// environ is the script's environment: the gate's own, with what the gate decides.
func (d *Decision) environ(base []string, c Caller) []string {
	env := make([]string, 0, len(base)+len(gateEnv))
	for _, e := range base {
		k, _, _ := strings.Cut(e, "=")
		if !slices.Contains(gateEnv, k) {
			env = append(env, e)
		}
	}
	env = append(env, "NODEMGR=1", "KHAOS_TRUST="+d.Trust, "KHAOS_CLIENT="+c.String())
	if c.Host != "" {
		env = append(env, "KHAOS_CALLER="+c.Host)
	}
	for _, k := range []string{EnvCredValue, EnvTSAuthKey} {
		if v, ok := d.Secrets[k]; ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

func environ(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, e := range env {
		if k, v, ok := strings.Cut(e, "="); ok {
			m[k] = v
		}
	}
	return m
}

// EngineRoles reads containers' khaos.node labels from Docker, connecting at the first
// question.
func EngineRoles(connect func() (docker.Engine, error)) RoleFunc {
	var e docker.Engine
	return func(ctx context.Context, name string) (string, error) {
		if e == nil {
			var err error
			if e, err = connect(); err != nil {
				return "", err
			}
		}
		ct, err := e.Container(ctx, name)
		if errors.Is(err, docker.ErrNotFound) {
			return "", nil
		}
		if err != nil {
			return "", err
		}
		return ct.Labels[model.LabelNode], nil
	}
}
