package update

import (
	"strings"

	"github.com/usersaynoso/marrow/internal/config"
)

// How is how to move this installation onto a release. There is a guide for
// each way it may have been installed that Marrow cannot tell apart from the
// inside; whoever is reading picks theirs.
type How struct {
	Intro  string  `json:"intro"` // "" when the guide speaks for itself
	Guides []Guide `json:"guides"`
}

// Guide is one numbered list. Title is empty when there is only one.
type Guide struct {
	Title string `json:"title"`
	Steps []Step `json:"steps"`
}

// Step is one thing to do, with the command that does it if there is one.
type Step struct {
	Text    string `json:"text"`
	Command string `json:"command"`
}

// howTo returns the steps for a system, nil when the release has nothing for
// it. has reports whether the release carries a file.
func howTo(version string, rt config.Runtime, has func(file string) bool) *How {
	switch rt.Kind {
	case "docker":
		return containerSteps("docker", "Docker", version)
	case "podman":
		return containerSteps("podman", "Podman", version)
	case "kubernetes":
		return kubernetesSteps(version)
	}
	file := FileFor(version, rt.OS, rt.Arch)
	switch {
	case rt.OS == "linux":
		return linuxSteps(version, rt, has)
	case !has(file):
		return nil
	case rt.OS == "windows":
		return &How{Guides: []Guide{{Steps: []Step{
			{Text: "On the computer Marrow runs on, download " + file + "."},
			{Text: "Open it and follow it through. It closes Marrow if it is running, and keeps your choices. If Windows says \"Windows protected your PC\", choose More info, then Run anyway."},
			{Text: "Open Marrow from the Start menu if it is not running already."},
		}}}}
	case rt.OS == "darwin":
		return macSteps(file, rt)
	}
	return nil
}

// containerSteps are for Docker, and for Podman, which takes the same
// commands. A container cannot reliably tell its own name, so "marrow", the
// name the documentation uses, stands in for it.
func containerSteps(tool, name, version string) *How {
	image := Image + ":" + version
	return &How{
		Intro: "Fetching a new image does not change a container that is already running. The container has to be made again from the new image, and that goes for the latest tag too. Do this on the machine that runs it.",
		Guides: []Guide{
			{Title: "If you use " + name + " Compose", Steps: []Step{
				{Text: "Open a terminal in the folder with your compose file. If the file names a version of Marrow, change it to " + version + "."},
				{Text: "Fetch the new image.", Command: tool + " compose pull"},
				{Text: "Make the container again from it and start it.", Command: tool + " compose up -d"},
			}},
			{Title: "If you started Marrow with " + tool + " run", Steps: []Step{
				{Text: "Find the name of the container. The commands below use marrow as an example: if yours is called something else, use that.", Command: tool + " ps"},
				{Text: "Have the command you first started it with to hand. If you no longer have it, this shows the folders, ports and settings in use. Your library and settings are in the folder mounted at /config.", Command: tool + " inspect marrow"},
				{Text: "Fetch the new image.", Command: tool + " pull " + image},
				{Text: "Stop the old container.", Command: tool + " stop marrow"},
				{Text: "Remove it. The folder mounted at /config is kept, because it is outside the container.", Command: tool + " rm marrow"},
				{Text: "Start Marrow with the same command as before, but with " + image + " as the image."},
			}},
		},
	}
}

func kubernetesSteps(version string) *How {
	return &How{Guides: []Guide{{Steps: []Step{
		{Text: "Set the image in your deployment to " + Image + ":" + version + " and apply it the way you usually do."},
		{Text: "If your deployment uses the latest tag instead, restart it so that it fetches the image again. The name marrow is an example: use your own.", Command: "kubectl rollout restart deployment/marrow"},
	}}}}
}

func macSteps(file string, rt config.Runtime) *How {
	const agent = "~/Library/LaunchAgents/io.github.usersaynoso.marrow.server.plist"
	stop := Step{Text: "Quit Marrow from its menu bar icon. If you have turned the icon off, quit marrow in Activity Monitor."}
	start := Step{Text: "Open Marrow from Applications."}
	// The desktop app starting at sign-in is launchd's doing too, but it is
	// quit and opened like any other app.
	if rt.Service == "launchd" && !rt.Desktop {
		stop = Step{Text: "Stop Marrow. This is for the launch agent that comes with Marrow: if you wrote your own, use its name.", Command: "launchctl unload " + agent}
		start = Step{Text: "Start Marrow again.", Command: "launchctl load " + agent}
	}
	start.Text += " If macOS refuses to open it, go to System Settings, Privacy & Security, and choose Open Anyway."
	return &How{Guides: []Guide{{Steps: []Step{
		{Text: "On the Mac that Marrow runs on, download " + file + "."},
		stop,
		{Text: "Open the disk image and drag Marrow onto Applications. Choose Replace when asked."},
		start,
	}}}}
}

// linuxSteps has a guide for each file that suits this chip. From the inside
// a package and a hand-made service look the same, so all are offered.
func linuxSteps(version string, rt config.Runtime, has func(string) bool) *How {
	url := func(file string) string {
		return "https://github.com/" + Repo + "/releases/download/v" + version + "/" + file
	}
	how := &How{Intro: "Follow the steps for the way you installed Marrow, on the machine it runs on."}
	add := func(title string, steps ...Step) {
		how.Guides = append(how.Guides, Guide{Title: title, Steps: steps})
	}
	packages := func() {
		chip := map[string]string{"amd64": "Intel-AMD", "arm64": "ARM"}[rt.Arch]
		if chip == "" {
			return
		}
		p := "Marrow-" + version + "-"
		restarted := "Install it. Marrow is restarted for you if its service was running."
		if f := p + "Debian-Ubuntu-" + chip + ".deb"; has(f) {
			add("If you installed the .deb package (Debian, Ubuntu)",
				Step{Text: "Download the new package.", Command: "wget " + url(f)},
				Step{Text: restarted, Command: "sudo apt install ./" + f})
		}
		if f := p + "Fedora-RedHat-" + chip + ".rpm"; has(f) {
			add("If you installed the .rpm package (Fedora, Red Hat)",
				Step{Text: "Download the new package.", Command: "curl -fLO " + url(f)},
				Step{Text: restarted, Command: "sudo dnf install ./" + f})
		}
		if f := p + "Alpine-" + chip + ".apk"; has(f) {
			add("If you installed the .apk package (Alpine)",
				Step{Text: "Download the new package.", Command: "wget " + url(f)},
				Step{Text: "Install it, as root.", Command: "apk add --allow-untrusted ./" + f},
				Step{Text: "Stop Marrow and start it again, the way you usually do."})
		}
	}
	file := FileFor(version, rt.OS, rt.Arch)
	folder := strings.TrimSuffix(file, ".tar.gz")
	fetch := []Step{
		{Text: "Download the new archive.", Command: "curl -fLO " + url(file)},
		{Text: "Unpack it.", Command: "tar -xzf " + file},
	}
	if rt.Desktop {
		if has(file) {
			add("If you unpacked the archive and ran install.sh", append(fetch,
				Step{Text: "Quit Marrow from its icon. If it has no icon, this stops it.", Command: "pkill -x marrow"},
				Step{Text: "Install the new version over the old one.", Command: "./" + folder + "/install.sh"},
				Step{Text: "Open Marrow from your applications menu."})...)
		}
		packages()
	} else {
		packages()
		if has(file) {
			add("If you unpacked the archive and run marrow yourself", append(fetch,
				Step{Text: "Stop Marrow, the way you usually do."},
				Step{Text: "Copy marrow and marrowctl from the new folder, " + folder + ", over the ones you use now. Leave your data folder where it is."},
				Step{Text: "Start Marrow again, from the same place and in the same way as before."})...)
		}
	}
	if len(how.Guides) == 0 {
		return nil
	}
	return how
}
