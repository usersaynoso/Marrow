package desktop

import (
	"os"
	"path/filepath"
	"strings"
)

// The arguments a start-at-login entry runs Marrow with. "--background"
// keeps the browser from opening on its own every time you sign in.
var autostartArgs = []string{"desktop", "--background"}

// selfPath is the program a start-at-login entry should run.
func selfPath() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return exe, nil
}

// launchAgent is the macOS LaunchAgent that starts exe when the user signs in.
func launchAgent(exe string) string {
	x := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace
	var args strings.Builder
	for _, a := range append([]string{exe}, autostartArgs...) {
		args.WriteString("    <string>" + x(a) + "</string>\n")
	}
	return `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<!-- Written by Marrow: "Start when I sign in". Turn it off in Marrow to remove it. -->
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>` + launchAgentLabel + `</string>
  <key>ProgramArguments</key>
  <array>
` + args.String() + `  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>ProcessType</key>
  <string>Interactive</string>
</dict>
</plist>
`
}

const launchAgentLabel = "io.github.usersaynoso.marrow"

// desktopEntry is the XDG autostart entry that starts exe at login on Linux.
func desktopEntry(exe string) string {
	// Quoting rules of the Desktop Entry Specification's Exec key.
	q := `"` + strings.NewReplacer(`\`, `\\\\`, `"`, `\"`, "`", "\\`", `$`, `\$`, `%`, `%%`).Replace(exe) + `"`
	return `[Desktop Entry]
Type=Application
Name=Marrow
Comment=Start Marrow when you sign in
Exec=` + q + " " + strings.Join(autostartArgs, " ") + `
Icon=marrow
Terminal=false
X-GNOME-Autostart-enabled=true
`
}

// runCommand is the command line stored in the Windows Run key.
func runCommand(exe string) string {
	return `"` + exe + `" ` + strings.Join(autostartArgs, " ")
}

func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func removeFile(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}
