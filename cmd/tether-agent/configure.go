package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"github.com/aceaura/tether/internal/config"
	"github.com/aceaura/tether/internal/guimode"
	"github.com/aceaura/tether/internal/term"
)

// Offered as the prompt default on first run. The relay URL is public
// (the pair code is the secret), matching the desktop prefill.
const defaultRelay = "tether1:ap-east-1:x6gt57fq2e"

func stdinIsTerminal() bool {
	st, err := os.Stdin.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}

// configureInteractively runs the setup wizard and persists the answers.
// It returns the updated settings so the caller can continue startup.
func configureInteractively(f config.File) (config.File, error) {
	updated, err := runConfigWizard(os.Stdin, term.Out, f)
	if err != nil {
		return f, err
	}
	if err := saveConfig(updated); err != nil {
		return f, err
	}
	term.Printf("saved %s\n\n", config.Path())
	return updated, nil
}

// runConfigWizard asks for the common settings, prompting with the existing
// or built-in defaults. Advanced knobs (-ttl / -idle / -pair-ttl) stay out of
// the wizard; any keys it does not manage are preserved on save.
func runConfigWizard(in io.Reader, out io.Writer, f config.File) (config.File, error) {
	r := bufio.NewReader(in)
	updated := config.File{}
	for k, v := range f {
		updated[k] = v
	}
	fmt.Fprintf(out, "tether-agent setup — saved to %s (env vars and flags still override it)\n\n", config.Path())

	ask := func(prompt string) (string, error) {
		fmt.Fprint(out, prompt)
		line, err := r.ReadString('\n')
		if err != nil {
			if err == io.EOF && strings.TrimSpace(line) != "" {
				return strings.TrimSpace(line), nil
			}
			return "", fmt.Errorf("setup aborted: input closed")
		}
		return strings.TrimSpace(line), nil
	}

	relayDef := f.GetOr(defaultRelay, "TETHER_RELAY_URL")
	for {
		s, err := ask(fmt.Sprintf("relay URL [%s]: ", relayDef))
		if err != nil {
			return nil, err
		}
		if s == "" {
			s = relayDef
		}
		if _, err := config.ParseRelayURL(s); err != nil {
			fmt.Fprintf(out, "  %v\n", err)
			continue
		}
		updated["TETHER_RELAY_URL"] = s
		break
	}

	modeDef := f.GetOr("auto", "TETHER_MODE")
	for {
		s, err := ask(fmt.Sprintf("mode (auto|gui|shell) [%s]: ", modeDef))
		if err != nil {
			return nil, err
		}
		if s == "" {
			s = modeDef
		}
		if s != "auto" && !guimode.Valid(s) {
			fmt.Fprintf(out, "  invalid mode %q (want auto, gui or shell)\n", s)
			continue
		}
		updated["TETHER_MODE"] = s
		break
	}

	longDef := strings.EqualFold(f.Get("TETHER_LONG"), "true")
	longHint := "y/N"
	if longDef {
		longHint = "Y/n"
	}
	s, err := ask(fmt.Sprintf("long-lived session, auto reconnect and re-pair? (%s): ", longHint))
	if err != nil {
		return nil, err
	}
	long := longDef
	switch strings.ToLower(s) {
	case "y", "yes":
		long = true
	case "n", "no":
		long = false
	}
	if long {
		updated["TETHER_LONG"] = "true"
	} else {
		delete(updated, "TETHER_LONG")
	}

	nameDef := f.Get("TETHER_NAME")
	s, err = ask(fmt.Sprintf("display name [%s]: ", nameDef))
	if err != nil {
		return nil, err
	}
	if s == "" {
		s = nameDef
	}
	if s != "" {
		updated["TETHER_NAME"] = s
	} else {
		delete(updated, "TETHER_NAME")
	}
	fmt.Fprintln(out)
	return updated, nil
}

// saveConfig writes the settings as sorted KEY=VALUE lines with 0600 perms.
func saveConfig(f config.File) error {
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return err
	}
	keys := make([]string, 0, len(f))
	for k := range f {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteString("# tether config (env vars and flags override)\n")
	for _, k := range keys {
		fmt.Fprintf(&b, "%s=%s\n", k, f[k])
	}
	return os.WriteFile(config.Path(), []byte(b.String()), 0o600)
}
