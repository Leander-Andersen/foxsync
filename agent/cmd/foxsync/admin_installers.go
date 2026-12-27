package main

// foxsync admin installers: the files that put foxsync on many computers, and the commands to use (DESIGN section 102).

import (
	"context"
	"flag"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	"foxsync/internal/api"
	"foxsync/internal/engine"
)

var installerAdminCommands = []adminCommand{
	{name: "installers", help: "the files that put foxsync on many computers, with the commands to use", run: cmdAdminInstallers},
}

// what may stand in a command somebody pastes: the server says these, so they are checked
var (
	installerName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._~-]{0,99}$`)
	installerSum  = regexp.MustCompile(`^[0-9a-f]{64}$`)
	productCode   = regexp.MustCompile(`^\{[0-9A-F-]{36}\}$`)
)

func cmdAdminInstallers(ctx context.Context, e *engine.Engine, args []string, out io.Writer) error {
	fs := flag.NewFlagSet("admin installers", flag.ContinueOnError)
	fs.SetOutput(out)
	asJSON := fs.Bool("json", false, "machine-readable output")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return usageErr("usage: foxsync admin installers [--json]")
	}
	i, err := e.API.Installers(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		return printJSON(out, i)
	}
	return printInstallers(out, strings.TrimRight(e.Cfg.Server, "/"), i)
}

func printInstallers(out io.Writer, server string, i *api.Installers) error {
	if i == nil || !installerName.MatchString(i.Version) {
		fmt.Fprintln(out, "This server has no installers yet. They come with a release that was built with them.")
		return nil
	}
	var routes []string
	for r, f := range i.Files {
		if installerName.MatchString(f.Name) && installerSum.MatchString(f.SHA256) && installerName.MatchString(r) {
			routes = append(routes, r)
		}
	}
	slices.Sort(routes)
	fmt.Fprintf(out, "Version %s. Each file only puts a starter on the computer; each person's foxsync comes from this server.\n\n", i.Version)
	for _, r := range routes {
		fmt.Fprintf(out, "%s/agent/setup/%s\n  saved as %s (%.1f MB)\n  sha256 %s\n", server, r, i.Files[r].Name, float64(i.Files[r].Size)/1e6, i.Files[r].SHA256)
	}
	if msi, ok := i.Files["windows.msi"]; ok && slices.Contains(routes, "windows.msi") {
		fmt.Fprintf(out, "\nInstalling with Intune or any other management tool? Use the MSI. The .exe is for one person who opens it\nthemselves: started by such a tool it would install for the wrong user.\n\nWindows, for everybody on a computer (as administrator):\n  msiexec /i %s /qn SERVER=%s\nRemove:\n  msiexec /x %s /qn\n", msi.Name, server, msi.Name)
		fmt.Fprintln(out, "Removing the MSI leaves each person's own copy, which goes on syncing. To end that too, remove their computers")
		fmt.Fprintln(out, `(foxsync admin devices revoke <id>) and run "%LOCALAPPDATA%\foxsync\foxsync.exe" uninstall --yes as that person.`)
		fmt.Fprintf(out, "Intune and other management tools: upload the MSI with the argument SERVER=%s.\nIntune (not yet tested by us): line-of-business app, device context, arguments SERVER=%s, Ignore app version = Yes.\n", server, server)
		if productCode.MatchString(msi.ProductCode) {
			fmt.Fprintf(out, "Product code: %s\n", msi.ProductCode)
		}
		fmt.Fprintf(out, "Policy value (people cannot change it):\n  reg add HKLM\\Software\\Policies\\foxsync /v ServerUrl /t REG_SZ /d %s /f\n", server)
	}
	if slices.ContainsFunc(routes, func(r string) bool { return strings.HasSuffix(r, ".deb") }) {
		fmt.Fprintf(out, "\nDebian and Ubuntu:\n  sudo apt install ./foxsync_%s_amd64.deb\n  sudo mkdir -p /etc/foxsync && echo %s | sudo tee /etc/foxsync/server\n", i.Version, server)
	}
	fmt.Fprintln(out, "\nEvery person still: opens foxsync, connects the computer on the website, saves the recovery key or gets the key")
	fmt.Fprintln(out, "from another computer of their own, and chooses what to sync.")
	fmt.Fprintln(out, "AppLocker's usual rules block programs in a person's folder, and Smart App Control does not start unknown programs.")
	fmt.Fprintf(out, "\nCheck a file: take pubkey.pem from the source code (agent/internal/release/pubkey.pem), not from the server, then\n"+
		"  curl -fsSO %[1]s/agent/%[2]s/installers.json -O %[1]s/agent/%[2]s/installers.json.sig\n"+
		"  openssl base64 -d -A -in installers.json.sig -out sig.bin\n"+
		"  openssl pkeyutl -verify -rawin -pubin -inkey pubkey.pem -sigfile sig.bin -in installers.json\n"+
		"and compare the file's SHA-256 with the one in installers.json.\n", server, i.Version)
	return nil
}
