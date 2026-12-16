// Package channelsetup handles interactive channel configuration without
// installing host integrations or starting workers.
package channelsetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Sunnyshinnny776/cross-ping/internal/paths"
)

var (
	errTerminal = errors.New("Run setup in an interactive terminal with input and output attached. Never pass credentials as arguments.")
	errCancel   = errors.New("Setup cancelled. Configuration unchanged.")
)

// Form remembers the first failure so later questions cannot consume input
// after an interrupt or use partial answers.
type Form struct {
	Out  io.Writer
	Read func(prompt string, hidden bool) (string, error)
	Err  error
}

func (f *Form) ask(prompt string, hidden bool) string {
	if f.Err != nil {
		return ""
	}
	s, err := f.Read(prompt+": ", hidden)
	if err != nil {
		f.Err = err
		return ""
	}
	if !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		f.Err = errors.New("Invalid input. Retry with a single line per answer.")
		return ""
	}
	return strings.TrimSpace(s)
}

func (f *Form) Text(label, old string) string {
	if old != "" {
		label += fmt.Sprintf(" [%q]", old)
	}
	if s := f.ask(label, false); s != "" {
		return s
	}
	return old
}

func (f *Form) Yes(label string, def bool) bool {
	hint := " [y/N]"
	if def {
		hint = " [Y/n]"
	}
	for f.Err == nil {
		switch strings.ToLower(f.ask(label+hint, false)) {
		case "y", "yes":
			return true
		case "n", "no":
			return false
		case "":
			return def && f.Err == nil
		}
		fmt.Fprintln(f.Out, "Enter y or n.")
	}
	return false
}

func Source(value, env string) string {
	if value != "" {
		return "private file"
	}
	return env
}

// Credential never resolves an environment variable into the value to save.
func (f *Form) Credential(label, old, env string) string {
	hint := "required"
	if old != "" {
		hint = "Enter keeps file value"
	} else if os.Getenv(env) != "" {
		hint = "Enter uses " + env
	}
	s := f.ask(label+" (hidden; "+hint+"; /env uses "+env+")", true)
	if s == "" {
		s = old
	} else if s == "/env" {
		s = ""
	}
	if s == "" && os.Getenv(env) == "" && f.Err == nil {
		f.Err = fmt.Errorf("Missing credential. Set %s or rerun setup and enter the value.", env)
	}
	return s
}

func Run[T any](ctx context.Context, in io.Reader, out io.Writer, channel string, edit func(context.Context, *Form, *T) error) error {
	input, ok := in.(*os.File)
	output, tty := out.(*os.File)
	if !ok || !tty || !terminal(input) || !terminal(output) {
		return errTerminal
	}
	ctx, stop := signal.NotifyContext(ctx, interrupts...)
	defer stop()
	f := &Form{Out: out}
	f.Read = func(prompt string, hidden bool) (string, error) {
		return readLine(ctx, input, output, prompt, hidden)
	}
	return configure(ctx, f, channel, edit)
}

func configure[T any](ctx context.Context, f *Form, channel string, edit func(context.Context, *Form, *T) error) error {
	home, err := paths.Home()
	if err != nil {
		return err
	}
	var cfg T
	file, err := load(home, channel+".json", &cfg)
	if err != nil {
		return err
	}
	fmt.Fprintf(f.Out, "Configure %s at %q. Enter keeps defaults. Ctrl-C cancels.\n", channel, file.path)
	if err := edit(ctx, f, &cfg); err != nil {
		return err
	}
	if f.Err != nil {
		return f.Err
	}
	fmt.Fprintf(f.Out, "Only %q will be replaced. Host integrations and running workers are unchanged.\n", file.path)
	if !f.Yes("Save configuration", false) {
		if f.Err != nil {
			return f.Err
		}
		return errCancel
	}
	if err := file.save(ctx, cfg); err != nil {
		return err
	}
	fmt.Fprintf(f.Out, "Saved %q. Worker connection and delivery are unverified.\n", file.path)
	fmt.Fprintf(f.Out, "Run cross-ping enable separately if needed. Supply any environment credentials to the worker and agent host.\nCheck cross-ping %[1]s status. If running, use cross-ping %[1]s stop before cross-ping %[1]s start. Check status again, then cross-ping list and test a reply. If connection fails, check settings with cross-ping %[1]s setup and retry.\n", channel)
	return nil
}

func readLine(ctx context.Context, in, out *os.File, prompt string, hidden bool) (line string, err error) {
	if ctx.Err() != nil {
		return "", errCancel
	}
	if hidden {
		restore, e := hide(in)
		if e != nil {
			return "", errTerminal
		}
		defer func() {
			if restore() != nil {
				err = errors.New("Could not restore terminal echo. Reset your terminal before retrying.")
			}
			fmt.Fprintln(out)
		}()
	}
	if _, err = fmt.Fprint(out, prompt); err != nil {
		return "", errTerminal
	}
	// A console read can stay blocked after a signal. Return to the CLI
	// immediately so it restores echo before exiting.
	done := make(chan string, 1)
	go func() {
		var buf [4096]byte
		n, e := in.Read(buf[:])
		if e != nil || n == 0 || buf[n-1] != '\n' {
			done <- ""
			return
		}
		done <- string(buf[:n])
	}()
	select {
	case <-ctx.Done():
		return "", errCancel
	case s := <-done:
		if s == "" || ctx.Err() != nil {
			return "", errCancel
		}
		return strings.TrimSuffix(strings.TrimSuffix(s, "\n"), "\r"), nil
	}
}
