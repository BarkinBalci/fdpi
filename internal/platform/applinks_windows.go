//go:build windows

package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/windows/registry"
)

// The Play button on Roblox's website opens a roblox-player: link. The
// browser starts the program for it with the browser's own environment,
// usually from before fdpi set HTTPS_PROXY. So while fdpi is on, Windows
// runs fdpi for these links, and fdpi starts the program they belong to
// (Roblox, or a launcher like Bloxstrap) with the proxy set.

// linkSchemes are the links that open the Roblox player.
var linkSchemes = []string{"roblox-player", "roblox"}

const (
	classesKey = `Software\Classes\`
	openKey    = `\shell\open`
	commandKey = openKey + `\command`

	// Kept next to the command fdpi replaces.
	originalValue = "fdpi.original" // the command that was there
	createdValue  = "fdpi.created"  // there was none: it's installed for all users

	friendlyName = "FriendlyAppName" // what browsers call the program when they ask
	linkAppName  = "Roblox"
)

func linkCommand(exe, scheme string) string {
	return `"` + exe + `"` + linkCommandArgs(scheme)
}

func linkCommandArgs(scheme string) string { return ` open-link ` + scheme + ` "%1"` }

func isOurLinkCommand(cmd, scheme string) bool {
	return strings.HasSuffix(cmd, linkCommandArgs(scheme))
}

// ClaimAppLinks makes Windows run exe for Roblox's links. Call it again now
// and then: Roblox and its launchers put themselves back when they update.
func ClaimAppLinks(exe string) error {
	var errs []error
	for _, scheme := range linkSchemes {
		if err := claimLink(scheme, exe); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", scheme, err))
		}
	}
	return errors.Join(errs...)
}

func claimLink(scheme, exe string) error {
	root := classesKey + scheme
	want := linkCommand(exe, scheme)
	if _, ok := UserString(root+commandKey, "DelegateExecute"); ok {
		return nil // Windows ignores the command: a Store app handles these
	}
	cur, typ, err := readCommand(registry.CURRENT_USER, root+commandKey)
	switch {
	case err == nil && cur == want:
		return nil
	case err == nil && isOurLinkCommand(cur, scheme):
		// Ours, from an fdpi somewhere else. What it replaced is still there.
		return SetUserString(root+commandKey, "", want)
	case err == nil && cur != "":
		if err := setUserStringAs(root+commandKey, originalValue, cur, typ); err != nil {
			return err
		}
		DeleteUserValue(root, createdValue)
	case errors.Is(err, registry.ErrNotExist):
		if keyExists(registry.CURRENT_USER, root) {
			return nil // opened some other way
		}
		if cmd, _, err := readCommand(registry.LOCAL_MACHINE, root+commandKey); err != nil || cmd == "" {
			return nil // Roblox isn't installed
		}
		if err := SetUserString(root, createdValue, "1"); err != nil {
			return err
		}
		if err := SetUserString(root, "URL Protocol", ""); err != nil {
			return err
		}
	default:
		return err
	}
	if _, ok := UserString(root+openKey, friendlyName); !ok {
		SetUserString(root+openKey, friendlyName, linkAppName)
	}
	return SetUserString(root+commandKey, "", want)
}

// releaseAppLinks gives Roblox's links back to the program they belong to.
func releaseAppLinks() {
	for _, scheme := range linkSchemes {
		releaseLink(scheme)
	}
}

func releaseLink(scheme string) {
	root := classesKey + scheme
	cur, _, err := readCommand(registry.CURRENT_USER, root+commandKey)
	ours := err == nil && isOurLinkCommand(cur, scheme)
	_, created := UserString(root, createdValue)
	orig, typ, origErr := readValue(registry.CURRENT_USER, root+commandKey, originalValue)
	if !ours && !created && origErr != nil {
		return // never touched
	}

	if v, _ := UserString(root+openKey, friendlyName); v == linkAppName {
		DeleteUserValue(root+openKey, friendlyName)
	}
	if ours && created {
		DeleteUserValue(root, createdValue)
		// Each of these fails if someone else has added to it since.
		for _, k := range []string{commandKey, openKey, `\shell`, ``} {
			if DeleteUserKey(root+k) != nil {
				break
			}
		}
		return
	}
	// If the command isn't ours any more, Roblox has written a newer one.
	if ours && origErr == nil && setUserStringAs(root+commandKey, "", orig, typ) != nil {
		return // keep the original for another try
	}
	if ours && origErr != nil {
		DeleteUserValue(root+commandKey, "") // nothing to go back to
	}
	DeleteUserValue(root+commandKey, originalValue)
	DeleteUserValue(root, createdValue)
}

// OpenAppLink opens a Roblox link with the program it belongs to, sending
// that program through proxy unless it's "".
func OpenAppLink(scheme, link, proxy string) error {
	if !slices.Contains(linkSchemes, scheme) {
		return fmt.Errorf("unknown link type %q", scheme)
	}
	link, err := cleanLink(scheme, link)
	if err != nil {
		return err
	}
	command, err := originalLinkCommand(scheme)
	if err != nil {
		return err
	}
	exe, cmdLine, err := fillCommand(command, link)
	if err != nil {
		return err
	}
	cmd := &exec.Cmd{
		Path:        exe,
		Dir:         filepath.Dir(exe),
		Env:         linkEnv(os.Environ(), proxy),
		SysProcAttr: &syscall.SysProcAttr{CmdLine: cmdLine},
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	// The browser let fdpi come to the front; pass that on.
	procAllowSetForegroundWindow.Call(uintptr(cmd.Process.Pid))
	return cmd.Process.Release()
}

// originalLinkCommand is the command that opens scheme's links without fdpi.
func originalLinkCommand(scheme string) (string, error) {
	path := classesKey + scheme + commandKey
	cmd, typ, err := readCommand(registry.CURRENT_USER, path)
	if err == nil && isOurLinkCommand(cmd, scheme) {
		cmd, typ, err = readValue(registry.CURRENT_USER, path, originalValue)
	}
	if err != nil {
		cmd, typ, err = readCommand(registry.LOCAL_MACHINE, path)
	}
	if err != nil || cmd == "" || isOurLinkCommand(cmd, scheme) {
		return "", errors.New("Roblox isn't installed")
	}
	if typ == registry.EXPAND_SZ {
		return registry.ExpandString(cmd)
	}
	return cmd, nil
}

// cleanLink checks that link, which comes from a website, is a scheme link,
// and encodes whatever could end the argument it's passed in.
func cleanLink(scheme, link string) (string, error) {
	if len(link) <= len(scheme) || !strings.EqualFold(link[:len(scheme)+1], scheme+":") {
		return "", fmt.Errorf("not a %s link", scheme)
	}
	if strings.ContainsFunc(link, func(r rune) bool { return r < ' ' || r == 0x7F }) {
		return "", errors.New("bad link")
	}
	return strings.NewReplacer(`"`, "%22", " ", "%20", `\`, "%5C").Replace(link), nil
}

// fillCommand puts link into a command from the registry, such as
// `"C:\...\RobloxPlayerBeta.exe" %1`, and finds the exe it starts.
func fillCommand(command, link string) (exe, cmdLine string, err error) {
	command = strings.TrimSpace(command)
	var args string
	if rest, ok := strings.CutPrefix(command, `"`); ok {
		if exe, args, ok = strings.Cut(rest, `"`); !ok {
			return "", "", errors.New("bad command")
		}
	} else {
		// Without quotes, the path may still have spaces in it.
		end := strings.Index(strings.ToLower(command)+" ", ".exe ")
		if end < 0 {
			return "", "", errors.New("bad command")
		}
		exe, args = command[:end+4], command[end+4:]
	}
	if !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Ext(exe), ".exe") {
		return "", "", errors.New("bad command")
	}
	args = strings.NewReplacer("%1", link, "%l", link, "%L", link).Replace(args)
	return exe, `"` + exe + `"` + args, nil
}

// ---- registry --------------------------------------------------------------

// readCommand reads a link's command: the key's default value.
func readCommand(root registry.Key, path string) (string, uint32, error) {
	return readValue(root, path, "")
}

func readValue(root registry.Key, path, name string) (string, uint32, error) {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return "", 0, err
	}
	defer k.Close()
	return k.GetStringValue(name)
}

func keyExists(root registry.Key, path string) bool {
	k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

// setUserStringAs sets a string of the given type: SZ or EXPAND_SZ.
func setUserStringAs(path, name, value string, typ uint32) error {
	if typ != registry.EXPAND_SZ {
		return SetUserString(path, name, value)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	return k.SetExpandStringValue(name, value)
}
