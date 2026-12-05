package gitx

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/hoomdev/hoomai/internal/procesos"
)

// maxBlobHead caps a single record read from HEAD in BytesEnHead: matches the
// findings cap, the largest record kind.
const maxBlobHead = 256 << 20

// salidaLectura runs a read-only git plumbing command bounded by tope without
// installing procesos' global signal handler (which would hijack the TUI's
// SIGTERM/SIGHUP/SIGINT cleanup in hoom tablero).
func salidaLectura(dir string, tope time.Duration, stdin io.Reader, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), tope)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", sinFsmonitor(args)...)
	cmd.Dir = dir
	cmd.Env = soloLectura()
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdin = stdin
	procesos.EnGrupo(cmd)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return nil, fmt.Errorf("%w en %s: git %s", errSinRespuesta, tope, strings.Join(args, " "))
	}
	if err != nil {
		return nil, fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.Bytes(), nil
}

// CatFileBatch reads the git blobs named in pedir in a single
// `git cat-file --batch` invocation, bounded by TopeListado. Missing,
// ambiguous, non-blob, or oversized (> max) objects are omitted.
func CatFileBatch(dir string, pedir []string, max int64) (map[string][]byte, error) {
	out := map[string][]byte{}
	if len(pedir) == 0 {
		return out, nil
	}
	var in bytes.Buffer
	for _, p := range pedir {
		in.WriteString(p + "\n")
	}
	raw, err := salidaLectura(dir, TopeListado, &in, "cat-file", "--batch")
	if err != nil {
		return nil, err
	}
	br := bufio.NewReader(bytes.NewReader(raw))
	for _, p := range pedir {
		cab, err := br.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("git cat-file --batch: %v", err)
		}
		linea := strings.TrimRight(cab, "\r\n")
		if strings.HasSuffix(linea, " missing") || strings.HasSuffix(linea, " ambiguous") {
			continue
		}
		campos := strings.Fields(linea)
		if len(campos) != 3 {
			continue
		}
		n, err := strconv.ParseInt(campos[2], 10, 64)
		if err != nil || n < 0 {
			return nil, fmt.Errorf("git cat-file --batch: tamano %q de %s", campos[2], p)
		}
		if n > max {
			if _, err := io.CopyN(io.Discard, br, n+1); err != nil {
				return nil, fmt.Errorf("git cat-file --batch: %v", err)
			}
			continue
		}
		buf := make([]byte, n+1)
		if _, err := io.ReadFull(br, buf); err != nil {
			return nil, fmt.Errorf("git cat-file --batch: %v", err)
		}
		if campos[1] == "blob" {
			out[p] = buf[:n]
		}
	}
	return out, nil
}

// BytesEnHead returns the bytes in HEAD of each ruta relative to dir (only
// those present as blobs in HEAD), using one rev-parse and one
// `git cat-file --batch` call.
func BytesEnHead(dir string, rutas []string) (map[string][]byte, error) {
	prefRaw, err := salidaLectura(dir, TopeListado, nil, "rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	prefijo := strings.TrimSpace(string(prefRaw))
	pedir := make([]string, 0, len(rutas))
	for _, r := range rutas {
		if !strings.ContainsAny(r, "\n\r") {
			pedir = append(pedir, "HEAD:"+prefijo+r)
		}
	}
	blobs, err := CatFileBatch(dir, pedir, maxBlobHead)
	if err != nil {
		return nil, err
	}
	head := make(map[string][]byte, len(blobs))
	for _, r := range rutas {
		if b, ok := blobs["HEAD:"+prefijo+r]; ok {
			head[r] = b
		}
	}
	return head, nil
}
