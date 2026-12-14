package migrations

import (
	"embed"
	"fmt"
	"io/fs"
)

//go:embed dispatch/*.sql notification/*.sql tracking/*.sql
var files embed.FS

func Dispatch() fs.FS { return serviceFS("dispatch") }

func Notification() fs.FS { return serviceFS("notification") }

func Tracking() fs.FS { return serviceFS("tracking") }

func serviceFS(service string) fs.FS {
	sub, err := fs.Sub(files, service)
	if err != nil {
		panic(fmt.Sprintf("migrations: embed %q: %v", service, err))
	}
	return sub
}
