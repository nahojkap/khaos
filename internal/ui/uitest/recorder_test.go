package uitest

import (
	"bytes"
	"reflect"
	"sync"
	"testing"

	"github.com/nahojkap/khaos/internal/ui"
)

// the same calls on a Term and a Recorder: the Recorder keeps them; its stdout matches the
// Term's for everything but table alignment
func TestRecorder(t *testing.T) {
	var out, errOut bytes.Buffer
	term := &ui.Term{Out: &out, Err: &errOut}
	r := &Recorder{}
	header, rows := []string{"NAME"}, [][]string{{"web"}}
	for _, u := range []ui.UI{term, r} {
		u.Logf("did %s", "it")
		u.Warnf("w")
		u.Printf("res %d\n", 1)
		u.Errorf("e\n")
		if err := u.JSON(map[string]int{"a": 1}); err != nil {
			t.Fatal(err)
		}
		if err := u.Table(header, rows); err != nil {
			t.Fatal(err)
		}
	}
	rows[0][0] = "changed" // the Recorder kept a copy
	want := []Call{
		{Kind: Log, Text: "did it"},
		{Kind: Warn, Text: "w"},
		{Kind: Print, Text: "res 1\n"},
		{Kind: Error, Text: "e\n"},
		{Kind: JSON, Text: "{\n  \"a\": 1\n}\n"},
		{Kind: Table, Header: []string{"NAME"}, Rows: [][]string{{"web"}}},
	}
	if got := r.Calls(); !reflect.DeepEqual(got, want) {
		t.Errorf("calls %#v,\nwant %#v", got, want)
	}
	if got := r.Texts(Warn); !reflect.DeepEqual(got, []string{"w"}) {
		t.Errorf("warnings %q", got)
	}
	if r.Stdout() != out.String() {
		t.Errorf("stdout %q, a Term's %q", r.Stdout(), out.String())
	}
}

func TestRecorderJSONError(t *testing.T) {
	r := &Recorder{}
	if err := r.JSON(func() {}); err == nil {
		t.Error("no error for a value JSON can't encode")
	}
	if len(r.Calls()) != 0 {
		t.Error("a failed JSON was recorded")
	}
}

func TestRecorderConcurrent(t *testing.T) {
	r := &Recorder{}
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() { defer wg.Done(); r.Logf("x") }()
	}
	wg.Wait()
	if n := len(r.Texts(Log)); n != 8 {
		t.Errorf("%d calls, want 8", n)
	}
}
