//go:build !windows && !darwin

package desktop

import (
	"fmt"
	"os"
	"os/exec"
)

func alert(title, message string) {
	fmt.Fprintf(os.Stderr, "%s: %s\n", title, message)
	if path, err := exec.LookPath("notify-send"); err == nil {
		_ = exec.Command(path, "--app-name=Marrow", "--icon=marrow", title, message).Run()
	}
}
