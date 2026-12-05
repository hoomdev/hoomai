//go:build linux

package archivo

import (
	"io/fs"
	"syscall"
)

func obtenerFirma(fi fs.FileInfo) firmaArchivo {
	f := firmaArchivo{
		size:  fi.Size(),
		mtime: fi.ModTime().UnixNano(),
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		f.conInodo = true
		f.dev = uint64(st.Dev)
		f.ino = uint64(st.Ino)
		f.ctimeSec = int64(st.Ctim.Sec)
		f.ctimeNs = int64(st.Ctim.Nsec)
	}
	return f
}
