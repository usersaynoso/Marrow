package desktop

import (
	"os/exec"
	"strconv"
)

func alert(title, message string) {
	script := "display alert " + strconv.Quote(title) + " message " + strconv.Quote(message)
	_ = exec.Command("osascript", "-e", script).Run()
}
