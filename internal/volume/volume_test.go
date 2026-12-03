package volume

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/docker/dockertest"
	"github.com/nahojkap/khaos/internal/errs"
	"github.com/nahojkap/khaos/internal/model"
	"github.com/nahojkap/khaos/internal/store"
	"github.com/nahojkap/khaos/internal/ui/uitest"
)

type chown struct {
	path     string
	uid, gid int
}

type fixture struct {
	v      *Volumes
	ui     *uitest.Recorder
	engine *dockertest.Engine
	chowns []chown
}

func setup(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{ui: &uitest.Recorder{}, engine: &dockertest.Engine{}}
	state := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	f.v = &Volumes{
		Dir: filepath.Join(state, "volumes"), Docker: f.engine, UI: f.ui,
		Chown: func(p string, uid, gid int) error { f.chowns = append(f.chowns, chown{p, uid, gid}); return nil },
	}
	return f
}

func name(t *testing.T, s string) model.VolumeName {
	t.Helper()
	n, err := model.ParseVolumeName(s)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func node(n, ws, vols string) docker.Container {
	return docker.Container{Name: n, Labels: map[string]string{
		model.LabelNode: model.KindKhaos, model.LabelWorkspace: ws, model.LabelVolumes: vols,
	}}
}

func mode(t *testing.T, path string) os.FileMode {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	return st.Mode() & (os.ModePerm | os.ModeSetgid | os.ModeSticky | os.ModeSetuid)
}

// what failed, for a check: the message, or "" for none
func what(err error) string {
	var e *errs.Error
	if errors.As(err, &e) {
		return e.What
	}
	if err != nil {
		return err.Error()
	}
	return ""
}

func TestCreate(t *testing.T) {
	f := setup(t)
	if err := f.v.Create(name(t, "shared"), DefaultOwner, DefaultMode); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(f.v.Dir, "shared", "data")
	if m := mode(t, f.v.Dir); m != 0o700 {
		t.Errorf("volumes: %v", m)
	}
	if m := mode(t, filepath.Join(f.v.Dir, "shared")); m != 0o700 {
		t.Errorf("the volume's folder: %v", m)
	}
	if m := mode(t, data); m != 0o770|os.ModeSetgid {
		t.Errorf("data: %v", m)
	}
	if !slices.Equal(f.chowns, []chown{{data, 1000, 1000}}) {
		t.Errorf("chown: %v", f.chowns)
	}
	want := "volume shared: " + data + " (1000:1000, 2770) — on a node: --workspace shared, or --volume shared:/mounts/<name>"
	if got := f.ui.Texts(uitest.Log); !slices.Equal(got, []string{want}) {
		t.Errorf("log: %q", got)
	}
	if _, err := os.Stat(filepath.Join(f.v.Dir, lockName)); err != nil {
		t.Errorf("no lock file: %v", err)
	}
}

func TestCreateOwnerAndMode(t *testing.T) {
	f := setup(t)
	o, err := model.ParseOwner("2000:3000")
	if err != nil {
		t.Fatal(err)
	}
	m, err := model.ParseDirMode("750")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.v.Create(name(t, "sets"), o, m); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(f.v.Dir, "sets", "data")
	if got := mode(t, data); got != 0o750 || !slices.Equal(f.chowns, []chown{{data, 2000, 3000}}) {
		t.Errorf("mode %v, chown %v", got, f.chowns)
	}
}

func TestCreateExists(t *testing.T) {
	f := setup(t)
	n := name(t, "shared")
	if err := f.v.Create(n, DefaultOwner, DefaultMode); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(f.v.Dir, "shared", "data", "keep")
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.chowns = nil
	err := f.v.Create(n, model.Owner{UID: 0, GID: 0}, DefaultMode)
	if what(err) != "volume 'shared' exists" || f.chowns != nil {
		t.Errorf("%v, chown %v", err, f.chowns)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Error("the volume's data was touched")
	}
	// a symlink by that name counts as there too, and isn't followed
	if err := os.Symlink(t.TempDir(), filepath.Join(f.v.Dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := f.v.Create(name(t, "link"), DefaultOwner, DefaultMode); what(err) != "volume 'link' exists" {
		t.Errorf("symlink: %v", err)
	}
}

// a failure half-way leaves nothing behind
func TestCreateFails(t *testing.T) {
	f := setup(t)
	f.v.Chown = func(string, int, int) error { return errors.New("chown: invalid argument") }
	err := f.v.Create(name(t, "big"), DefaultOwner, DefaultMode)
	if what(err) != "couldn't create volume 'big'" || !strings.Contains(err.Error(), "invalid argument") {
		t.Errorf("%v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.v.Dir, "big")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("left behind: %v", err)
	}
}

// $STATE_DIR/volumes is made root-only, and a symlink there is refused, not followed;
// $STATE_DIR itself is never made
func TestDir(t *testing.T) {
	f := setup(t)
	f.v.Dir = filepath.Join(t.TempDir(), "nostate", "volumes")
	if err := f.v.Create(name(t, "a"), DefaultOwner, DefaultMode); what(err) != "can't use "+f.v.Dir {
		t.Errorf("no $STATE_DIR: %v", err)
	}
	if _, err := os.Stat(filepath.Dir(f.v.Dir)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("$STATE_DIR was made: %v", err)
	}

	f = setup(t)
	if err := os.MkdirAll(f.v.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := f.v.Create(name(t, "a"), DefaultOwner, DefaultMode); err != nil {
		t.Fatal(err)
	}
	if m := mode(t, f.v.Dir); m != 0o700 {
		t.Errorf("not made 0700: %v", m)
	}

	f = setup(t)
	elsewhere := t.TempDir()
	if err := os.Symlink(elsewhere, f.v.Dir); err != nil {
		t.Fatal(err)
	}
	err := f.v.Create(name(t, "a"), DefaultOwner, DefaultMode)
	if what(err) != "can't use "+f.v.Dir || !strings.Contains(err.Error(), "symlink") {
		t.Errorf("%v", err)
	}
	if err := f.v.Remove(context.Background(), name(t, "a")); what(err) != "can't use "+f.v.Dir {
		t.Errorf("remove: %v", err)
	}
	if entries, _ := os.ReadDir(elsewhere); len(entries) != 0 {
		t.Errorf("wrote through the symlink: %v", entries)
	}
	if got, err := f.v.List(context.Background()); got != nil || err == nil {
		t.Errorf("list through the symlink: %v, %v", got, err)
	}
}

func TestList(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	// none yet: no folder, and Docker isn't asked
	f.engine.Err = errors.New("not asked")
	if got, err := f.v.List(ctx); got != nil || err != nil {
		t.Fatalf("%v, %v", got, err)
	}
	f.engine.Err = nil
	for _, n := range []string{"shared", "shared2", "solo"} {
		if err := f.v.Create(name(t, n), DefaultOwner, DefaultMode); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(f.v.Dir, "shared", "data", "f"), make([]byte, 64<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	// not volumes: a bad name, no data, data a symlink, the volume a symlink, a file
	for _, d := range []string{"Bad/data", "nodata", "datalink"} {
		if err := os.MkdirAll(filepath.Join(f.v.Dir, d), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(f.v.Dir, "datalink", "data")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(f.v.Dir, "shared"), filepath.Join(f.v.Dir, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.v.Dir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f.engine.All = []docker.Container{
		node("a", "shared", ""),
		node("b", "", "solo:/mounts/s:rw,shared:/mounts/x:ro"),
		node("c", "", "shared2:/mounts/y:rw"), // shared2, not shared
		node("d", "shared2", "shared:/mounts/z:ro"),
		{Name: "ctl", Labels: map[string]string{model.LabelNode: model.KindController, model.LabelWorkspace: "shared"}},
	}
	got, err := f.v.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	me := strconv.Itoa(os.Getuid()) + ":" + strconv.Itoa(os.Getgid()) // the fake chown changed nothing
	var names []string
	for _, i := range got {
		names = append(names, i.Name.String())
		if i.Owner != me || i.Mode != "2770" || i.Size == "" || i.Size == "?" {
			t.Errorf("%s: %+v", i.Name, i)
		}
	}
	if !slices.Equal(names, []string{"shared", "shared2", "solo"}) {
		t.Fatalf("listed %v", names)
	}
	if !slices.Equal(got[0].UsedBy, []string{"a(ws)", "b", "d"}) || !slices.Equal(got[1].UsedBy, []string{"c", "d(ws)"}) ||
		!slices.Equal(got[2].UsedBy, []string{"b"}) {
		t.Errorf("used by: %v / %v / %v", got[0].UsedBy, got[1].UsedBy, got[2].UsedBy)
	}
	if !strings.HasSuffix(got[0].Size, "K") {
		t.Errorf("size with 64K in it: %s", got[0].Size)
	}
	f.engine.Err = errors.New("Cannot connect to the Docker daemon")
	if _, err := f.v.List(ctx); what(err) != "can't list the khaos nodes" {
		t.Errorf("Docker down: %v", err)
	}
}

func TestRemove(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	n := name(t, "shared")
	if err := f.v.Remove(ctx, n); what(err) != "no volume 'shared'" {
		t.Errorf("missing: %v", err)
	}
	if err := f.v.Create(n, DefaultOwner, DefaultMode); err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(f.v.Dir, "shared", "data")
	f.engine.All = []docker.Container{node("vb", "shared", ""), node("vh", "shared", "x:/mounts/x:rw"), node("vz", "", "shared:/mounts/s:ro")}
	err := f.v.Remove(ctx, n)
	if what(err) != "volume 'shared' is used by vb(ws), vh(ws), vz (running or stopped)" {
		t.Errorf("in use: %v", err)
	}
	f.engine.All, f.engine.Err = nil, errors.New("Cannot connect to the Docker daemon")
	if err := f.v.Remove(ctx, n); what(err) != "can't list the khaos nodes" {
		t.Errorf("Docker down: %v", err)
	}
	if _, err := os.Stat(data); err != nil {
		t.Fatal("refused, but the data is gone")
	}
	f.engine.Err = nil
	f.ui = &uitest.Recorder{}
	f.v.UI = f.ui
	if err := f.v.Remove(ctx, n); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(f.v.Dir, "shared")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("still there: %v", err)
	}
	if got := f.ui.Texts(uitest.Log); !slices.Equal(got, []string{"volume shared removed, with its data"}) {
		t.Errorf("log: %q", got)
	}
}

// a symlink in the volumes folder is never followed to delete
func TestRemoveSymlink(t *testing.T) {
	f := setup(t)
	if err := f.v.Create(name(t, "real"), DefaultOwner, DefaultMode); err != nil {
		t.Fatal(err)
	}
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "precious"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(f.v.Dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := f.v.Remove(context.Background(), name(t, "link")); what(err) != "no volume 'link'" {
		t.Errorf("%v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "precious")); err != nil {
		t.Error("deleted through the symlink")
	}
}

// create and remove wait for the lock node add holds (khaos-nodes.sh: flock on the same
// file) from its checks until docker run has returned
func TestLock(t *testing.T) {
	f := setup(t)
	n := name(t, "shared")
	if err := f.v.Create(n, DefaultOwner, DefaultMode); err != nil {
		t.Fatal(err)
	}
	held, err := store.Acquire(filepath.Join(f.v.Dir, lockName))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error)
	go func() { done <- f.v.Remove(context.Background(), n) }()
	select {
	case err := <-done:
		t.Fatalf("didn't wait for the lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if err := held.Release(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestData(t *testing.T) {
	f := setup(t)
	n := name(t, "shared")
	if _, err := f.v.Data(n); err == nil || err.Error() != "no volume 'shared' — create it first: volume create shared" {
		t.Errorf("%v", err)
	}
	if err := f.v.Create(n, DefaultOwner, DefaultMode); err != nil {
		t.Fatal(err)
	}
	if d, err := f.v.Data(n); err != nil || d != filepath.Join(f.v.Dir, "shared", "data") {
		t.Errorf("%q %v", d, err)
	}
	// its data a symlink: not there
	data := filepath.Join(f.v.Dir, "shared", "data")
	if err := os.Rename(data, data+".x"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(data+".x", data); err != nil {
		t.Fatal(err)
	}
	if _, err := f.v.Data(n); err == nil {
		t.Error("a symlink")
	}
}
