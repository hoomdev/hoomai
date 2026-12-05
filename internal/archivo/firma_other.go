//go:build !darwin && !freebsd && !openbsd && !netbsd && !dragonfly && !linux

package archivo

import "io/fs"

func obtenerFirma(fi fs.FileInfo) firmaArchivo {
	return firmaArchivo{
		size:  fi.Size(),
		mtime: fi.ModTime().UnixNano(),
	}
}
