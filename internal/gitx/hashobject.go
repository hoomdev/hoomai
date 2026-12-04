package gitx

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/procesos"
)

// hashObjectConTope runs git with args in dir bounded by tope, in a process
// group of its own (procesos.Arrancar): a clean filter git runs for it, and
// whatever that filter leaves running, end with it. Past tope the group dies
// and it is errSinRespuesta; a git that fails is an error with its stderr.
// Its output is trimmed.
func hashObjectConTope(dir string, tope time.Duration, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tope)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", sinFsmonitor(args)...)
	cmd.Dir = dir
	cmd.Env = soloLectura()
	cmd.WaitDelay = 2 * time.Second
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := procesos.Arrancar(cmd); err != nil {
		return "", err
	}
	err := cmd.Wait()
	procesos.Liberar(cmd.Process.Pid)
	if ctx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("%w en %s: git %s", errSinRespuesta, tope, strings.Join(args, " "))
	}
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return strings.TrimSpace(out.String()), nil
}
