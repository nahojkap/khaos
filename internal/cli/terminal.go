package cli

import (
	"os"
	"os/signal"
	"syscall"

	"github.com/nahojkap/khaos/internal/docker"
	"github.com/nahojkap/khaos/internal/tty"
)

// haveTerminal: stdin and stdout are a terminal ('cred login' needs one).
func haveTerminal() bool { return tty.IsTerminal(os.Stdin) && tty.IsTerminal(os.Stdout) }

// terminal is this terminal for a container ('cred login'): raw, with its size, and told
// when it's resized. done puts it back.
func terminal() (t docker.Terminal, done func(), err error) {
	f, err := tty.Open()
	if err != nil {
		return t, nil, err
	}
	restore, err := tty.Raw(f)
	if err != nil {
		_ = f.Close()
		return t, nil, err
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGWINCH)
	resized, stop := make(chan struct{}, 1), make(chan struct{})
	go func() {
		for {
			select {
			case <-sig:
				select {
				case resized <- struct{}{}:
				default:
				}
			case <-stop:
				return
			}
		}
	}()
	t = docker.Terminal{In: f, Out: os.Stdout, Size: func() (uint, uint) { return tty.Size(f) }, Resized: resized}
	return t, func() {
		signal.Stop(sig)
		close(stop)
		restore()
		_ = f.Close() // ends the copy of what's typed: the next prompt gets it
	}, nil
}
