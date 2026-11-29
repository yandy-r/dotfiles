package omarchy

import osexec "os/exec"

// runSh runs script with /bin/sh and returns its stdout.
func runSh(script string) (string, error) {
	out, err := osexec.Command("/bin/sh", "-c", script).Output()
	return string(out), err
}
