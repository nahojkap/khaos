package gate

import (
	"os"
	"strings"
	"syscall"
	"time"

	"github.com/nahojkap/khaos/internal/util"
)

// maxCommand is how much of a command the log keeps.
const maxCommand = 600

// auditor writes the audit log: $STATE_DIR/khaos-nodemgr.log ('khaos-nodes.sh manager
// logs'), and the container's log ('docker logs nodemgr') through PID 1's stderr.
type auditor struct {
	log, console string
	now          func() time.Time
	caller       Caller
	warn         func(format string, args ...any)
}

// write logs one line: the time (as date -Is writes it; 'manager status' reads it back),
// the caller, and msg. Nothing in the line is a control character, so a caller can't
// forge lines.
func (a *auditor) write(msg string) {
	line := util.Printable(a.now().Format("2006-01-02T15:04:05-07:00") + " " + a.caller.String() + " " + msg)
	if err := appendLine(a.log, line, os.O_CREATE|syscall.O_NOFOLLOW); err != nil {
		a.warn("can't write the audit log %s", a.log)
	}
	_ = appendLine(a.console, "khaos gate: "+line, 0) // PID 1's stderr is a link to follow
}

func appendLine(path, line string, flags int) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|flags, 0o644) // #nosec G302 G304 -- the log is the host's, as before; the path comes from khaos.conf
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// command is args as the log shows them: shell-quoted, the secrets' values redacted, at
// most maxCommand bytes.
func command(args []string) string {
	words := make([]string, len(args))
	for i, a := range args {
		if i > 0 && secretOptions[args[i-1]] != "" {
			a = util.Redacted
			words[i] = a
			continue
		}
		words[i] = util.Quote(a)
	}
	s := strings.Join(words, " ")
	if len(s) > maxCommand {
		s = strings.ToValidUTF8(s[:maxCommand], "") + " …"
	}
	return s
}
