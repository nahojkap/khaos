package cred

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

// login is a Login with a node image that's fine, and a proxy that lets everything through.
func login(missing []string, up bool) (*Login, *[]string) {
	var asked []string
	return &Login{
		Image: func(_ context.Context, ref string) (string, error) {
			asked = append(asked, ref)
			return "khaos-node:latest", nil
		},
		Lets: func(_ context.Context, d []string) ([]string, bool, error) {
			asked = append(asked, d...)
			return missing, up, nil
		},
		NodeProxy: "http://10.20.0.10:3128", KhaosNet: "khaos", KhaosPrefix: "10.20", CtrlPrefix: "10.21", Domain: "khaos.internal",
	}, &asked
}

func TestLoginCreate(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	l, asked := login(nil, true)
	if err := f.c.LoginCreate(ctx, prov(t, "claude"), l); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(*asked, []string{"", "claude.ai", "platform.claude.com", "api.anthropic.com"}) {
		t.Errorf("asked %q", *asked)
	}
	if len(f.engine.Created) != 1 || f.engine.Ran != nil {
		t.Fatalf("created %+v, ran %+v", f.engine.Created, f.engine.Ran)
	}
	s := f.engine.Created[0]
	env := append([]string{"HOME=/tmp", "DISABLE_AUTOUPDATER=1"}, model.ProxyEnv("http://10.20.0.10:3128", "khaos.internal", "10.20", "10.21")...)
	if s.Name != "khaos-cred-login" || s.Image != "khaos-node:latest" || s.Hostname != "" || s.Restart != "" ||
		len(s.Labels) != 1 || s.Labels[model.LabelNode] != model.KindLogin ||
		s.Network != "khaos" || s.IP != "" || !slices.Equal(s.DNS, []string{"10.20.1.2"}) ||
		!slices.Equal(s.DNSSearch, []string{"h1.khaos.internal", "khaos.internal"}) ||
		s.User != "1000:1000" || !slices.Equal(s.Env, env) || s.WorkingDir != "/tmp" ||
		!slices.Equal(s.Entrypoint, []string{"/usr/local/bin/claude"}) || !slices.Equal(s.Cmd, []string{"setup-token"}) ||
		!s.Interactive || !s.ReadOnly || !slices.Equal(s.CapDrop, []string{"ALL"}) ||
		!slices.Equal(s.SecurityOpt, []string{"no-new-privileges"}) || s.PidsLimit != 256 ||
		!slices.Equal(s.Mounts, []docker.Mount{{Target: "/tmp", Tmpfs: true, TmpfsSize: 64 << 20}}) {
		t.Errorf("%+v", s)
	}
	if p := f.ui.Texts(uitest.Print); !slices.Equal(p, []string{"khaos-cred-login\n"}) {
		t.Errorf("stdout %q", p)
	}
	if w := f.ui.Texts(uitest.Warn); w != nil {
		t.Errorf("%q", w)
	}

	// again: the old one goes first, with its volumes
	f.ui = &uitest.Recorder{}
	f.c.UI = f.ui
	if err := f.c.LoginCreate(ctx, prov(t, "claude"), l); err != nil {
		t.Fatal(err)
	}
	if len(f.engine.Removed) != 1 || !f.engine.Removed[0].Volumes || len(f.engine.Created) != 2 {
		t.Errorf("%+v", f.engine.Removed)
	}
}

func TestLoginProxyWarnings(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		missing []string
		up      bool
		want    string
	}{
		{nil, false, "the edge proxy isn't running on this host — the login can't reach claude.ai"},
		{
			[]string{"claude.ai", "api.anthropic.com"},
			true,
			"the proxy doesn't allow claude.ai api.anthropic.com — the login needs them: proxy domains add claude.ai api.anthropic.com",
		},
	} {
		f := setup(t)
		l, _ := login(c.missing, c.up)
		if err := f.c.LoginCreate(ctx, prov(t, "claude"), l); err != nil || len(f.engine.Created) != 1 {
			t.Fatal(err)
		}
		if w := f.ui.Texts(uitest.Warn); !slices.Equal(w, []string{c.want}) {
			t.Errorf("%q", w)
		}
	}
}

func TestLoginRefused(t *testing.T) {
	ctx := context.Background()
	notLogin := ctr("khaos-cred-login")
	notLogin.Labels = map[string]string{model.LabelNode: model.KindKhaos}
	for _, c := range []struct {
		name  string
		p     string
		nodes []docker.Container
		set   func(l *Login)
		want  string
	}{
		{"copilot", "copilot", nil, nil, "cred login: only claude — for the others: cred set PROVIDER (a key or token you paste)"},
		{"no NODE_PROXY", "claude", nil, func(l *Login) { l.NodeProxy = "" }, "no proxy for khaos nodes (NODE_PROXY): the login needs it"},
		{"the image", "claude", nil, func(l *Login) {
			l.Image = func(context.Context, string) (string, error) { return "", &errs.Error{What: "reserved"} }
		}, "reserved"},
		{
			"not ours", "claude",
			[]docker.Container{notLogin},
			nil,
			"a container named khaos-cred-login exists that isn't the login container; not touching it",
		},
		{"the proxy can't be read", "claude", nil, func(l *Login) {
			l.Lets = func(context.Context, []string) ([]string, bool, error) { return nil, true, errors.New("unreadable") }
		}, "unreadable"},
	} {
		f := setup(t, c.nodes...)
		l, _ := login(nil, true)
		if c.set != nil {
			c.set(l)
		}
		if err := f.c.LoginCreate(ctx, prov(t, c.p), l); what(err) != c.want {
			t.Errorf("%s: %v", c.name, err)
		}
		if f.engine.Created != nil || f.engine.Removed != nil || f.ui.Texts(uitest.Print) != nil {
			t.Errorf("%s: something done", c.name)
		}
	}
}

func TestLoginDone(t *testing.T) {
	ctx := context.Background()
	f := setup(t)
	if err := f.c.LoginDone(ctx); err != nil || f.engine.Removed != nil {
		t.Errorf("none: %v", err)
	}
	f = setup(t, docker.Container{Name: "khaos-cred-login", Labels: map[string]string{model.LabelNode: model.KindLogin}})
	if err := f.c.LoginDone(ctx); err != nil || len(f.engine.Removed) != 1 || !f.engine.Removed[0].Volumes {
		t.Errorf("%v %+v", err, f.engine.Removed)
	}
	f = setup(t, ctr("khaos-cred-login"))
	if err := f.c.LoginDone(ctx); err == nil || f.engine.Removed != nil {
		t.Errorf("not ours: %v", err)
	}
}
