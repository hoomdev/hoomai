package gitx

import (
	"bytes"
	"context"
	"fmt"
	"io"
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
	out, err := SalidaConTope(dir, tope, nil, args...)
	return strings.TrimSpace(string(out)), err
}

// SalidaConTope runs git with args in dir, stdin its input (nil for none),
// the way hoom reads a tree: core.fsmonitor off, no optional locks, in a
// process group of its own bounded by tope. Past tope the group dies, the
// hooks and filters git started with it, and it is an error that says git
// did not answer; a git that fails is an error with its stderr. Its stdout
// comes untrimmed (lo-cerrado-se-archiva, finding 0f4078).
func SalidaConTope(dir string, tope time.Duration, stdin io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tope)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", sinFsmonitor(args)...)
	cmd.Dir = dir
	cmd.Env = soloLectura()
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = stdin
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := procesos.Arrancar(cmd); err != nil {
		return nil, err
	}
	err := cmd.Wait()
	procesos.Liberar(cmd.Process.Pid)
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%w en %s: git %s", errSinRespuesta, tope, strings.Join(args, " "))
	}
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}
