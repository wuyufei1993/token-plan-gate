//go:build !webui

package webassets

import (
	"io/fs"
	"os"
)

func Files() fs.FS { return os.DirFS("apps/server-web/dist") }
