//go:build windows || linux || (darwin && cgo)

package desktop

import (
	"runtime"

	"fyne.io/systray"
)

// TraySupported reports whether this build can show an icon. Mac builds made
// without cgo (anything cross-compiled from another system) cannot.
const TraySupported = true

// RunTray shows the icon and blocks until it is closed. It must be called
// from the main goroutine. On a Mac it never returns: the process ends when
// the icon is quit, after o.OnExit has run.
func RunTray(o TrayOptions) {
	systray.Run(func() { trayReady(o) }, o.OnExit)
}

// QuitTray closes the icon from another goroutine.
func QuitTray() { systray.Quit() }

func trayReady(o TrayOptions) {
	if runtime.GOOS == "darwin" {
		systray.SetTemplateIcon(trayIcon, trayIcon)
	} else {
		systray.SetIcon(trayIcon)
		systray.SetTitle("Marrow")
	}
	systray.SetTooltip("Marrow")

	open := systray.AddMenuItem("Open Marrow", "Open Marrow in your browser")
	systray.AddSeparator()
	label := "Start Marrow when I sign in"
	if o.Companion {
		label = "Show this icon when I sign in"
	}
	var auto *systray.MenuItem
	if AutostartSupported() {
		auto = systray.AddMenuItemCheckbox(label, "", Autostart())
		systray.AddSeparator()
	}
	quitLabel := "Quit Marrow"
	if o.Companion {
		quitLabel = "Close this icon"
	}
	quit := systray.AddMenuItem(quitLabel, "")

	report := func(msg string, err error) {
		if err != nil && o.Log != nil {
			o.Log(msg, err)
		}
	}
	// A plain click opens Marrow where the system tells clicks apart
	// (Windows, most Linux desktops); the menu is on the other button.
	if runtime.GOOS != "darwin" {
		systray.SetOnTapped(func() { report("open browser", OpenBrowser(o.URL)) })
	}
	var autoClicked chan struct{} // nil, so never chosen, without the menu item
	if auto != nil {
		autoClicked = auto.ClickedCh
	}
	go func() {
		for {
			select {
			case <-open.ClickedCh:
				report("open browser", OpenBrowser(o.URL))
			case <-autoClicked:
				on := !auto.Checked()
				if err := SetAutostart(on); err != nil {
					report("start at sign-in", err)
					continue
				}
				if on {
					auto.Check()
				} else {
					auto.Uncheck()
				}
			case <-quit.ClickedCh:
				systray.Quit()
				return
			}
		}
	}()
}
